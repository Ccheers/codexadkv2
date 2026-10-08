package codex

import "context"

// startupGate 串行化**本进程内**的 app-server 启动：spawn 子进程 + initialize 握手这段
// 窗口，一次只放一个通过。
//
// 为什么需要它：新起的 app-server 会在 CODEX_HOME 下开一批 SQLite 状态库，缺库/待迁移时
// 要新建文件、跑迁移、做回填。sqlx 的 SQLite migrator 没有跨进程互斥（lock() 是空实现，
// 只靠事务 + busy_timeout），多个 app-server 同时初始化同一个 CODEX_HOME 必然有输家，
// 输家拿到的是不可重试的硬错误（建表撞车 / 库被锁）；而 codex 自 #22580 起「状态库打不开
// 就直接退出」，于是输的那次启动整体失败——调用方看到的是 initialize 握手失败：
//
//	Error: failed to initialize sqlite state runtime under <CODEX_HOME>: ...
//
// 实测（macOS，codex-cli 0.149.0）：全新 CODEX_HOME 并发起 8 个 app-server，每轮都有
// 3~7 个以该错误退出；已初始化过的 CODEX_HOME 并发 8 个 0 失败；只删掉 6 个库里的 1 个
// 再并发 8 个，1 个失败。上游只为 unix-socket transport 加了 CODEX_HOME 级启动锁
// （openai/codex#23516），stdio（`codex app-server`，本包使用的就是它）没有这层保护，
// 故由客户端把这段危险窗口收口。
//
// 作用域是**进程内全局**，不按 CODEX_HOME 分桶：踩同一批文件的前提是进程内已有并发的
// 启动，而按主目录分桶要多维护一份键、还拿不到比「一次只放一个」更多的东西（一个进程正常
// 只服务一个主目录）。跨进程的并发（另有一方也用同一个 CODEX_HOME 起 app-server）不在
// 本闸门的覆盖范围内——那需要文件锁，且要由 app-server 自己实现才完备。
var startupGate = make(chan struct{}, 1)

// withStartupGate 在持有启动闸门的前提下执行 fn。ctx 取消时不再排队等待，直接返回 ctx
// 的错误——闸门的持有者最坏会占到握手超时（默认 30s），排队方不该被拖过自己的 deadline。
func withStartupGate[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	select {
	case startupGate <- struct{}{}:
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	defer func() { <-startupGate }()
	return fn()
}

// StartupError 报告「app-server 子进程没能起来」：spawn 之后、initialize 握手前/中失败
// （子进程自己退出、握手被拒或超时）。与「子进程起来了、但请求被拒」（配置/参数类错误）
// 区分开——前者往往是一次瞬态失败（典型成因见 startupGate 的说明），重试一次通常就能成，
// 后者重试多少次都一样。
//
// 调用方据此决定重试策略：
//
//	var startup *codex.StartupError
//	if errors.As(err, &startup) { ... }
//
// 正文保留原样（含子进程 stderr 尾巴），Err 是底层原因，Unwrap 暴露它。
type StartupError struct {
	// Err 是底层失败原因（可能是 jsonrpc.ErrConnClosed、握手的 deadline 错误等）。
	Err error
}

func (e *StartupError) Error() string { return e.Err.Error() }

func (e *StartupError) Unwrap() error { return e.Err }
