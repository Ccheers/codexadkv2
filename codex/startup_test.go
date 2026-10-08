package codex_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccheers/codexadkv2/codex"
)

// okInitialize 是握手成功时 app-server 的应答。
func okInitialize() map[string]any {
	return map[string]any{
		"userAgent":      "codex-fake/1.0",
		"codexHome":      "/tmp/codex-home",
		"platformFamily": "unix",
		"platformOs":     "linux",
	}
}

// TestNewSerializesAppServerStartup 钉住启动串行化：spawn + 握手这段窗口一次只放一个
// 通过。这段窗口里 app-server 会同时对同一个 CODEX_HOME 做状态库的首次初始化，而
// sqlx 的 SQLite migrator 没有跨进程互斥——并发就是「有一个 app-server 起不来」
// （实测全新 CODEX_HOME 并发 8 个，每轮 3~4 个以 failed to initialize sqlite state
// runtime 退出）。见 startupGate 的说明。
func TestNewSerializesAppServerStartup(t *testing.T) {
	const clients = 4

	var active, maxActive int64
	entered := make(chan struct{}, clients)
	release := make(chan struct{})
	var once sync.Once
	freeAll := func() { once.Do(func() { close(release) }) }
	// 断言失败提前退出时也要放行：被卡住的握手 goroutine 会一直占着启动闸门，泄漏到
	// 同包后续用例上（它们会静默地永远等不到闸门）。
	t.Cleanup(freeAll)

	servers := make([]*fakeServer, clients)
	for i := range servers {
		srv := newFakeServer(t)
		// 每个 client 一个自己的 transport（一个 fakeServer 只服务一条连接），但共用同一段
		// 卡住的握手逻辑：谁进来就记一次并发数，并停在这里等测试放行。
		srv.handle("initialize", func(json.RawMessage, json.RawMessage) (any, map[string]any) {
			cur := atomic.AddInt64(&active, 1)
			for {
				old := atomic.LoadInt64(&maxActive)
				if cur <= old || atomic.CompareAndSwapInt64(&maxActive, old, cur) {
					break
				}
			}
			entered <- struct{}{}
			<-release
			atomic.AddInt64(&active, -1)
			return okInitialize(), nil
		})
		servers[i] = srv
	}

	opened := make([]*codex.Client, clients)
	errs := make([]error, clients)
	var wg sync.WaitGroup
	for i := range servers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			opened[i], errs[i] = codex.New(context.Background(), codex.WithTransport(servers[i]))
		}(i)
	}

	// 第一个进到握手里之后，剩下的必须卡在闸门上——它们连 initialize 都不该发出去。
	<-entered
	select {
	case <-entered:
		t.Fatal("第二个 app-server 在第一个握手完成前就开始了启动：启动没有被串行化")
	case <-time.After(250 * time.Millisecond):
	}
	freeAll()
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
		t.Cleanup(func() { _ = opened[i].Close() })
	}
	if got := atomic.LoadInt64(&maxActive); got != 1 {
		t.Fatalf("同时握手的 app-server 数 = %d, want 1", got)
	}
}

// TestNewStartupSerializationRespectsContext 排队等闸门时 ctx 一取消就返回：闸门持有者
// 最坏会占到握手超时（默认 30s），排队方不该被拖过自己的 deadline。
func TestNewStartupSerializationRespectsContext(t *testing.T) {
	holder := newFakeServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	freeAll := func() { once.Do(func() { close(release) }) }
	t.Cleanup(freeAll)
	holder.handle("initialize", func(json.RawMessage, json.RawMessage) (any, map[string]any) {
		close(entered)
		<-release
		return okInitialize(), nil
	})
	go func() { _, _ = codex.New(context.Background(), codex.WithTransport(holder)) }()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	waiter := newFakeServer(t)
	started := time.Now()
	_, err := codex.New(ctx, codex.WithTransport(waiter))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("排队方等了 %s 才返回，没看出 deadline", elapsed)
	}
	if calls := waiter.calledMethods(); len(calls) != 0 {
		t.Fatalf("排队中不该发出任何请求, got %v", calls)
	}
}

// TestHandshakeFailureIsStartupError 钉住可判别的「子进程没起来」：握手失败要能以
// *codex.StartupError 认出来（调用方据此决定重试），正文保持既有形状不变。
func TestHandshakeFailureIsStartupError(t *testing.T) {
	srv := newFakeServer(t)
	srv.replyError("initialize", -32600, "state db unavailable")

	_, err := codex.New(context.Background(), codex.WithTransport(srv))
	if err == nil {
		t.Fatal("握手被拒时 New 该失败")
	}
	var startup *codex.StartupError
	if !errors.As(err, &startup) {
		t.Fatalf("err = %v (%T), want *codex.StartupError", err, err)
	}
	if !strings.Contains(err.Error(), "codex: initialize failed") {
		t.Fatalf("正文 = %q, want 保留「codex: initialize failed」", err.Error())
	}
}
