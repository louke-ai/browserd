package toolrpc

import (
	"encoding/json"
	"testing"
)

func TestHumanAssistWithEvidenceSerialization(t *testing.T) {
	ev := []EvidenceBlock{
		{
			Type:  "live_view",
			Title: "远程实时交互视图",
			Items: map[string]any{
				"protocol":    "louke-live-sse",
				"stream_path": "/live/live_abc/stream",
				"input_path":  "/live/live_abc/input",
			},
		},
		{
			Type:  "kv",
			Title: "现场信息",
			Items: map[string]any{"guard_code": "captcha_detected"},
		},
	}
	res := HumanAssistWithEvidence("human assistance required", "captcha_detected", "Complete verification", ev, map[string]any{"url": "https://example.com"}, map[string]any{"status": "human_assist"})
	if res.Outcome != OutcomeHumanAssist || res.HumanAssist == nil {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded ExecuteResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded.HumanAssist == nil || len(decoded.HumanAssist.Evidence) != 2 {
		t.Fatalf("expected 2 evidence blocks after round-trip, got %+v", decoded.HumanAssist)
	}
	if decoded.HumanAssist.Evidence[0].Type != "live_view" {
		t.Fatalf("expected first evidence block type live_view, got %q", decoded.HumanAssist.Evidence[0].Type)
	}
	if decoded.HumanAssist.Evidence[0].Items["stream_path"] != "/live/live_abc/stream" {
		t.Fatalf("unexpected stream_path: %+v", decoded.HumanAssist.Evidence[0].Items)
	}
}
