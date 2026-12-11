package claude

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRewriteClaudeToolIDsPairsAndSanitizes(t *testing.T) {
	input := []byte(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_a/b","name":"lookup","input":{} }]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_a/b","content":"ok"}]}]}`)
	got := RewriteClaudeToolIDs(input)
	assert.Contains(t, string(got), `"id":"toolu_a_b"`)
	assert.Contains(t, string(got), `"tool_use_id":"toolu_a_b"`)
}

func TestRewriteClaudeToolIDsKeepsNativeIDs(t *testing.T) {
	input := []byte(`{"messages":[{"content":[{"type":"tool_use","id":"toolu_native"},{"type":"tool_result","tool_use_id":"toolu_native"}]}]}`)
	assert.Equal(t, input, RewriteClaudeToolIDs(input))
}

func TestRewriteClaudeToolIDsDisambiguatesCollisions(t *testing.T) {
	input := []byte(`{"messages":[{"content":[{"type":"tool_use","id":"x"},{"type":"tool_use","id":"toolu_x"},{"type":"tool_result","tool_use_id":"x"}]}]}`)
	got := RewriteClaudeToolIDs(input)
	var body struct {
		Messages []struct {
			Content []struct {
				ID        string `json:"id"`
				ToolUseID string `json:"tool_use_id"`
			} `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(got, &body))
	assert.NotEqual(t, "toolu_x", body.Messages[0].Content[0].ID)
	assert.Equal(t, body.Messages[0].Content[0].ID, body.Messages[0].Content[2].ToolUseID)
	assert.Equal(t, "toolu_x", body.Messages[0].Content[1].ID)
}

func TestRewriteClaudeToolIDsIsDeterministic(t *testing.T) {
	input := []byte(`{"messages":[{"content":[{"type":"tool_use","id":"call_repeat"}]}]}`)
	assert.True(t, bytes.Equal(RewriteClaudeToolIDs(input), RewriteClaudeToolIDs(input)))
}

func TestRewriteClaudeToolIDsReturnsOriginalBytesWhenUnchanged(t *testing.T) {
	for _, input := range [][]byte{
		[]byte(" { \"messages\" : [] } "),
		[]byte(`{"messages":[{"content":[{"type":"tool_use","id":"toolu_native"}]}]}`),
		{},
		[]byte(`{"messages":`),
	} {
		got := RewriteClaudeToolIDs(input)
		assert.Equal(t, input, got)
	}
}

func TestRewriteClaudeToolIDsEditsOnlyTheIDBytes(t *testing.T) {
	input := []byte(`{"z":1,"a":12345678901234567890,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call_c37f3c17a981","name":"t","input":{"q":"<b>&","y":2,"x":1}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_c37f3c17a981","content":"ok"}]}]}`)
	want := bytes.ReplaceAll(input, []byte("call_c37f3c17a981"), []byte("toolu_c37f3c17a981"))
	assert.Equal(t, string(want), string(RewriteClaudeToolIDs(input)))
}

func TestRewriteClaudeToolIDsLeavesToolInputsAlone(t *testing.T) {
	input := []byte(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_ok","name":"t","input":{"type":"tool_use","id":"call_inside"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_ok","content":[{"type":"tool_use","id":"call_nested"}]}]}]}`)
	assert.Equal(t, input, RewriteClaudeToolIDs(input))
}

func TestRewriteClaudeToolIDsSkipsStringContent(t *testing.T) {
	input := []byte(`{"messages":[{"role":"user","content":"hello"}]}`)
	assert.Equal(t, input, RewriteClaudeToolIDs(input))
}
