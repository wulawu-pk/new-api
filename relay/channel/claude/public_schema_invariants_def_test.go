package claude

import (
	"encoding/json"
	"testing"
)

// Repro D2: relay/channel/claude/public_schema.go:230-239, 344-356
// projectClaudeBlock validates `blockType` using `gjson.GetBytes(..., "type")`
// (first-key-wins), then calls `pickClaudeFields`, which iterates every key and
// calls `sjson.SetRawBytes(out, key, v.Raw)` (last-key-wins overwrite).
// A duplicate `"type"` key lets a disallowed / private block type pass through
// the allow-list, or mixes fields from one variant under another variant's type.
func TestDomainD2_ProjectClaudeMessage_DuplicateTypeKeyBypass(t *testing.T) {
	// Case 1: Disallowed private type passes through under validated "text" schema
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
	if gotType != "private_unknown" {
		t.Fatalf("expected counterexample emitted type 'private_unknown', got %q (out=%s)", gotType, string(out))
	}
	t.Logf("CONFIRMED D2 COUNTEREXAMPLE (disallowed block type): input=%s -> output=%s", payload, out)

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
	if decodedCaller.Content[0].Caller["type"] != "direct" || decodedCaller.Content[0].Caller["tool_id"] != "internal_tool" {
		t.Fatalf("expected cross-variant caller smuggling, got %v (out=%s)", decodedCaller.Content[0].Caller, string(outCaller))
	}
	t.Logf("CONFIRMED D2 COUNTEREXAMPLE (caller cross-variant): output=%s", outCaller)
}
