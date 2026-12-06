package claude

import (
	"encoding/json"
	"testing"
)

// The emitted discriminator and projected fields must describe the same variant.
func TestDomainD2_ProjectClaudeMessage_FirstTypeSelectsSchema(t *testing.T) {
	payload := []byte(`{"type":"message","content":[{"type":"text","text":"hi","type":"private_unknown"}]}`)
	out := ProjectClaudeMessage(payload, nil)

	var decoded struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal projected message failed: %v", err)
	}
	if len(decoded.Content) != 1 {
		t.Fatalf("expected 1 block in output, got %d (%s)", len(decoded.Content), string(out))
	}
	gotType, _ := decoded.Content[0]["type"].(string)
	if gotType != "text" {
		t.Fatalf("expected validated text block, got %q (out=%s)", gotType, out)
	}

	// Case 2: Cross-variant field smuggling on caller discriminated union
	// `code_execution_20250825` allows `tool_id`; `direct` forbids `tool_id`.
	callerPayload := []byte(`{"type":"message","content":[{"type":"tool_use","id":"t1","name":"f","input":{},"caller":{"type":"code_execution_20250825","tool_id":"internal_tool","type":"direct"}}]}`)
	outCaller := ProjectClaudeMessage(callerPayload, nil)
	var decodedCaller struct {
		Content []struct {
			Caller map[string]any `json:"caller"`
		} `json:"content"`
	}
	if err := json.Unmarshal(outCaller, &decodedCaller); err != nil {
		t.Fatalf("unmarshal caller output failed: %v", err)
	}
	if decodedCaller.Content[0].Caller["type"] != "code_execution_20250825" || decodedCaller.Content[0].Caller["tool_id"] != "internal_tool" {
		t.Fatalf("caller type and fields must belong to the first variant: %s", outCaller)
	}
	direct := ProjectClaudeMessage([]byte(`{"type":"message","content":[{"type":"tool_use","caller":{"type":"direct","type":"code_execution_20250825","tool_id":"internal_tool"}}]}`), nil)
	if string(direct) != `{"type":"message","content":[{"type":"tool_use","caller":{"type":"direct"}}]}` {
		t.Fatalf("direct caller must not acquire fields from another variant: %s", direct)
	}
}
