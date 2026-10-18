package codex

import (
	"encoding/json"
	"testing"
)

// ImageInput must keep sending a plain url image; 0.163 added the mutually
// exclusive fileId alternative, so url is now an optional pointer on the wire.
func TestImageInputMarshalsURL(t *testing.T) {
	raw, err := json.Marshal(ImageInput("https://example.com/a.png"))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["type"] != "image" || got["url"] != "https://example.com/a.png" {
		t.Fatalf("ImageInput JSON = %s", raw)
	}
	if _, ok := got["fileId"]; ok {
		t.Fatalf("ImageInput JSON unexpectedly carries fileId: %s", raw)
	}
}
