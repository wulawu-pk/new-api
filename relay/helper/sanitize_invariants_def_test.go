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

	if len(dropped) == 0 {
		t.Fatal("expected duplicate usage member to be dropped")
	}
	var parsed struct {
		Usage struct {
			PromptTokensDetails map[string]any `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal sanitized output failed: %v", err)
	}
	if _, exists := parsed.Usage.PromptTokensDetails["upstream_secret"]; exists || parsed.Usage.PromptTokensDetails["cached_tokens"] != float64(5) {
		t.Fatalf("unexpected sanitized details: %s", out)
	}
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
	if decoded.Type != "other" || decoded.Message.ID != "msg_upstream_9" || decoded.Message.Usage["input_tokens"] != float64(1) {
		t.Fatalf("unexpected normalized frame: %s", out)
	}
	if _, exists := decoded.Message.Usage["upstream_secret"]; exists {
		t.Fatalf("unexpected usage member: %s", out)
	}
}
