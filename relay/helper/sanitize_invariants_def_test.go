package helper

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// Repro D1: relay/helper/usage_sanitize.go:37-112
// SanitizeCompatibleChatUsage only splices when `drop` is called (`changed == true`).
// In rebuildUsageFields (line 90), a duplicate allow-listed nested object key hits
// `if seen[name] { return true }` without recursing or invoking `drop`.
// Therefore, when the first nested object is clean and the second duplicate nested
// object carries non-allow-listed fields, `changed` stays false and the raw payload
// is returned verbatim — leaking the extra field to any last-key-wins JSON parser
// (such as Go's encoding/json, JS JSON.parse, Python json.loads).
func TestDomainD1_SanitizeCompatibleChatUsage_DuplicateNestedKeyBypass(t *testing.T) {
	payload := []byte(`{"usage":{"prompt_tokens_details":{"cached_tokens":5},"prompt_tokens_details":{"cached_tokens":99,"upstream_secret":"LEAK"}}}`)

	var dropped []string
	out := SanitizeCompatibleChatUsage(payload, func(name string) {
		dropped = append(dropped, name)
	})

	// Confirm the bug exists in current implementation:
	// 1. drop callback was never called
	if len(dropped) != 0 {
		t.Fatalf("expected drop callback not to be invoked (repro precondition), got %v", dropped)
	}
	// 2. Last-key-wins parser (Go encoding/json) observes the leaked secret key!
	var parsed struct {
		Usage struct {
			PromptTokensDetails map[string]any `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal sanitized output failed: %v", err)
	}
	leaked, exists := parsed.Usage.PromptTokensDetails["upstream_secret"]
	if !exists || leaked != "LEAK" {
		t.Fatalf("expected counterexample leak of upstream_secret='LEAK', got exists=%v val=%v out=%s", exists, leaked, string(out))
	}
	t.Logf("CONFIRMED D1 COUNTEREXAMPLE: SanitizeCompatibleChatUsage returned %s; last-key-wins parser sees upstream_secret=%v", string(out), leaked)
}

// Verification D3 (Model Artifact): relay/helper/claude_message_id.go:23-35,48
// Confirms that tidwall/gjson already unescapes JSON \uXXXX sequences into Result.Str,
// so the initial Z3 model assumption that .Str was un-unescaped is a Model Artifact.
func TestDomainD3_NormalizeClaudeMessageID_UnicodeEscapeModelArtifact(t *testing.T) {
	inKeyEscape := []byte(`{"type":"message","\u0069d":"resp_secret_123"}`)
	outKeyEscape := NormalizeClaudeMessageID(inKeyEscape)
	var decoded1 map[string]any
	if err := json.Unmarshal(outKeyEscape, &decoded1); err != nil {
		t.Fatalf("unmarshal case 1 failed: %v", err)
	}
	if decoded1["id"] != "msg_secret_123" {
		t.Fatalf("expected gjson .Str to unescape key and normalize to msg_secret_123, got %v (raw=%s)", decoded1["id"], string(outKeyEscape))
	}

	inValEscape := []byte(`{"type":"message","id":"\u0072esp_secret_123"}`)
	outValEscape := NormalizeClaudeMessageID(inValEscape)
	var decoded2 map[string]any
	if err := json.Unmarshal(outValEscape, &decoded2); err != nil {
		t.Fatalf("unmarshal case 2 failed: %v", err)
	}
	if decoded2["id"] != "msg_secret_123" {
		t.Fatalf("expected gjson .Str to unescape value and normalize to msg_secret_123, got %q (raw=%s)", decoded2["id"], string(outValEscape))
	}
	t.Logf("VERIFIED D3 MODEL ARTIFACT: tidwall/gjson unescapes \\uXXXX into .Str; both cases normalize cleanly to %q", decoded2["id"])
}

// Repro D6: relay/helper/usage_sanitize.go:286-293 & claude_message_id.go:14-53
// ClaudeUsageForClient dispatches on `gjson.GetBytes(payload, "type")` (first-key-wins)
// without deduplicating top-level `type`. With duplicate `type` keys, a last-key-wins
// client interprets the frame as `message_start` and reads unsanitized `message.usage`
// and unnormalized `message.id`.
func TestDomainD6_ClaudeUsageForClient_DuplicateTypeRoutingBypass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	payload := []byte(`{"type":"other","type":"message_start","message":{"id":"resp_upstream_9","usage":{"input_tokens":1,"upstream_secret":"LEAK"}}}`)
	out := ClaudeUsageForClient(c, payload)

	var decoded struct {
		Type    string `json:"type"`
		Message struct {
			ID    string         `json:"id"`
			Usage map[string]any `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded.Type != "message_start" {
		t.Fatalf("expected last-key-wins type=message_start, got %q", decoded.Type)
	}
	if decoded.Message.ID != "resp_upstream_9" {
		t.Fatalf("expected bypassed message.id='resp_upstream_9', got %q", decoded.Message.ID)
	}
	if decoded.Message.Usage["upstream_secret"] != "LEAK" {
		t.Fatalf("expected leaked message.usage.upstream_secret='LEAK', got %v", decoded.Message.Usage)
	}
	t.Logf("CONFIRMED D6 COUNTEREXAMPLE: ClaudeUsageForClient returned %s; last-key-wins client sees type=%q, message.id=%q, message.usage.upstream_secret=%v",
		string(out), decoded.Type, decoded.Message.ID, decoded.Message.Usage["upstream_secret"])
}
