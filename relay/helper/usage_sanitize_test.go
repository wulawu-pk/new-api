package helper

import (
	"fmt"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCompatibleChatUsage(t *testing.T) {
	const counts = `"prompt_tokens":209,"completion_tokens":397,"total_tokens":606,"prompt_tokens_details":{"cached_tokens":192}`
	const private = `,"input_tokens":209,"output_tokens":397,"input_tokens_details":null,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0`
	// Recorded DeepSeek response from pydantic/pydantic-ai, tests/models/cassettes/test_deepseek/test_deepseek_max_tokens_limits_output.yaml.
	const deepSeek = `"prompt_tokens":15,"completion_tokens":8,"total_tokens":23,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":15`
	for _, tc := range []struct{ in, want string }{
		{`  { "usage" : {` + counts + private + `} } `, `  { "usage" : {` + counts + `} } `},
		{`{"usage":{` + deepSeek + `,"cost":2}}`, `{"usage":{` + deepSeek + `}}`},
		{`{"usage":{"total_tokens":9007199254740993,"prompt_tokens_details":{"audio_tokens":1e2,"x":0}}}`, `{"usage":{"total_tokens":9007199254740993,"prompt_tokens_details":{"audio_tokens":1e2}}}`},
		{`{"usage":{"prompt_tokens_details":{"cached_tokens":3,"cache_write_tokens":4,"cache_write_tokens_details":{"ttl_30m_tokens":1,"ttl_12h_tokens":3},"cache_creation_input_tokens":4,"cached_creation_tokens":4},"prompt_cache_hit_tokens":3,"prompt_cache_miss_tokens":4}}`, `{"usage":{"prompt_tokens_details":{"cached_tokens":3},"prompt_cache_hit_tokens":3,"prompt_cache_miss_tokens":4}}`},
		{`{"usage":null,"us\u0061ge":{"private":3}}`, `{"usage":null,"us\u0061ge":{}}`},
	} {
		require.Equal(t, tc.want, string(SanitizeCompatibleChatUsage([]byte(tc.in), nil)))
	}
	for _, baseline := range []string{"", `{"usage":`, `{"id":1}`, ` { "usage" : null } `, `{"usage":[1]}`, ` { "usage" : { "prompt_tokens": 0, "total_tokens": 1e2 } } `} {
		require.Equal(t, baseline, string(SanitizeCompatibleChatUsage([]byte(baseline), func(key string) { t.Fatalf("unexpected drop: %s", key) })))
	}
}

func TestClaudeUsageSchema(t *testing.T) {
	const raw = `{"id":"m","usage":{"input_tokens":123,"output_tokens":45,"output_tokens_details":{"thinking_tokens":7,"private":1},"claude_cache_creation_5_m_tokens":9,"claude_cache_creation_1_h_tokens":10,"billing_usage":{"private":1},"cache_creation_input_tokens":11,"cache_read_input_tokens":12,"server_tool_use":{"web_fetch_requests":2,"web_search_requests":3,"private":1},"inference_geo":"global","service_tier":"standard","speed":"fast","private":1}}`
	want := `{"id":"m","usage":{"input_tokens":123,"output_tokens":45,"output_tokens_details":{"thinking_tokens":7},"cache_creation_input_tokens":11,"cache_read_input_tokens":12,"server_tool_use":{"web_fetch_requests":2,"web_search_requests":3},"inference_geo":"global","service_tier":"standard","speed":"fast"}}`
	require.Equal(t, want, string(SanitizeClaudeUsageBytes([]byte(raw), nil)))

	const delta = `{"type":"message_delta","usage":{"input_tokens":123,"output_tokens":45,"output_tokens_details":{"thinking_tokens":7},"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":6},"cache_creation_input_tokens":11,"cache_read_input_tokens":12,"server_tool_use":{"web_fetch_requests":2,"web_search_requests":3},"inference_geo":"global","service_tier":"standard","speed":"fast","billing_usage":{"x":1}}}`
	const deltaWant = `{"type":"message_delta","usage":{"input_tokens":123,"output_tokens":45,"output_tokens_details":{"thinking_tokens":7},"cache_creation_input_tokens":11,"cache_read_input_tokens":12,"server_tool_use":{"web_fetch_requests":2,"web_search_requests":3}}}`
	require.Equal(t, deltaWant, string(SanitizeClaudeUsageAt([]byte(delta), "usage", true, nil)))
}

func TestWireUsageSchema(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		clean           func([]byte) []byte
	}{
		{"nested chat", `{"id":"p","usage":{"total_tokens":9007199254740993,"cost":3,"prompt_tokens_details":{"cached_tokens":-1,"cache_write_tokens":1,"cache_creation_input_tokens":2,"cached_creation_tokens":3,"cache_write_tokens_details":{"ttl_30m_tokens":4,"ttl_12h_tokens":5},"cached_tokens_details":{"audio_tokens":1e2,"private":1}},"completion_tokens_details":{"rejected_prediction_tokens":0,"private":3}},"usage":{"cost":4}}`, `{"id":"p","usage":{"total_tokens":9007199254740993,"prompt_tokens_details":{"cached_tokens":-1,"cached_tokens_details":{"audio_tokens":1e2}},"completion_tokens_details":{"rejected_prediction_tokens":0}}}`, SanitizeChatUsageBytes},
		{"nested responses", `{"input_tokens":7,"output_tokens":2,"total_tokens":9,"input_tokens_details":{"cached_tokens":3,"cache_write_tokens":4,"cache_write_tokens_details":{"ttl_30m_tokens":1,"ttl_12h_tokens":3},"cache_creation_input_tokens":4,"cached_creation_tokens":4},"output_tokens_details":{"reasoning_tokens":1}}`, `{"input_tokens":7,"output_tokens":2,"total_tokens":9,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":1}}`, SanitizeResponsesUsageObject},
		{"surrounding bytes", `  { "id": 1, "response" : { "usage": {"total_tokens":1e2,"private":4}, "id":"r" } } `, `  {"id":1,"response":{"usage":{"total_tokens":1e2},"id":"r"}} `, func(p []byte) []byte { return SanitizeResponsesUsageAt(p, "response.usage") }},
		{"duplicate count", `{"input_tokens":-1,"input_tokens":3,"input_tokens_details":{},"cost":2}`, `{"input_tokens":-1,"input_tokens_details":{}}`, SanitizeResponsesUsageObject},
		{"null then duplicate", `{"usage":null,"usage":{"billing_usage":{"claude_usage":1}}}`, `{"usage":null}`, SanitizeChatUsageBytes},
		{"type then duplicate", `{"usage":[],"usage":{"billing_usage":{"claude_usage":1}}}`, `{}`, SanitizeChatUsageBytes},
		{"nested duplicate parent", `{"response":{"usage":null},"response":{"usage":{"billing_usage":{"claude_usage":1}}}}`, `{"response":{"usage":null}}`, func(p []byte) []byte { return SanitizeResponsesUsageAt(p, "response.usage") }},
		{"nested missing stays byte-identical", "{\n \"response\" : {\"id\":\"r\"},\n \"type\":\"x\"}", "{\n \"response\" : {\"id\":\"r\"},\n \"type\":\"x\"}", func(p []byte) []byte { return SanitizeResponsesUsageAt(p, "response.usage") }},
		{"invalid", `{"usage":{`, `{"usage":{`, SanitizeChatUsageBytes}, {"absent", "", "", SanitizeChatUsageBytes}, {"null", `{"usage":null}`, `{"usage":null}`, SanitizeChatUsageBytes}, {"type", `{"usage":[]}`, `{}`, SanitizeChatUsageBytes}, {"nested type", `{"response":{"usage":0,"id":1}}`, `{"response":{"id":1}}`, func(p []byte) []byte { return SanitizeResponsesUsageAt(p, "response.usage") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.clean([]byte(tc.raw))
			require.Equal(t, tc.want, string(got))
			if gjson.Valid(tc.raw) {
				require.True(t, gjson.ValidBytes(got))
			}
		})
	}
}

func TestClaudeUsageNullableMembers(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		delta bool
	}{
		{`{"usage":{"input_tokens":1,"output_tokens":2,"cache_creation_input_tokens":null,"cache_read_input_tokens":null,"cache_creation":null,"output_tokens_details":null,"server_tool_use":null,"inference_geo":null,"service_tier":null,"speed":null}}`, false},
		{`{"usage":{"input_tokens":null,"output_tokens":2,"cache_creation_input_tokens":null,"cache_read_input_tokens":null,"output_tokens_details":null,"server_tool_use":null}}`, true},
	} {
		assert.JSONEq(t, tc.raw, string(SanitizeClaudeUsageAt([]byte(tc.raw), "usage", tc.delta, nil)))
	}
}

func TestClaudeUsageCopiesOpaquePayloadBytes(t *testing.T) {
	raw := []byte(`{"id":"\u0041","content":[{"type":"thinking","thinking":"\u0042","signature":"\u0043"},{"type":"tool_use","id":"\u0044","input":{ "n" : 1e2 },"caller":{ "type" : "direct" }}],"usage":{"input_tokens":1e2,"output_tokens":0,"billing_usage":{"secret":1}}}`)
	out := SanitizeClaudeUsageBytes(raw, nil)
	for _, path := range []string{"id", "content", "content.0.signature", "content.0.thinking", "content.1.id", "content.1.input", "content.1.caller", "usage.input_tokens"} {
		assert.Equal(t, gjson.GetBytes(raw, path).Raw, gjson.GetBytes(out, path).Raw, path)
	}
	assert.NotContains(t, string(out), "billing_usage")
}

func TestClaudeUsageForClientAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, kind := range []string{"message", "message_start", "message_delta"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		raw := `{"type":"` + kind + `","usage":{"input_tokens":1,"output_tokens":2,"output_tokens_details":{"thinking_tokens":0,"private":"secret-value"},"claude_cache_creation_5_m_tokens":11,"billing_usage":{"private":"secret-value"}}}`
		if kind == "message_start" {
			raw = `{"type":"message_start","message":` + raw + `}`
		}
		for range 2 {
			ClaudeUsageForClient(c, []byte(raw))
		}
		audit := relaycommon.PeekClaudeSanitizeAudit(c)
		fields, _ := audit.Map()["dropped_fields"].([]string)
		assert.ElementsMatch(t, []string{"usage.output_tokens_details.private", "usage.claude_cache_creation_5_m_tokens", "usage.billing_usage"}, fields)
		assert.NotContains(t, fmt.Sprint(audit.Map()), "secret-value")
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, raw := range []string{`{"type":"message_delta","delta":{}}`, `{"type":"message_start","message":{"content":[]}}`, `{"type":"message","usage":{"input_tokens":1,"output_tokens":2}}`} {
		ClaudeUsageForClient(c, []byte(raw))
	}
	assert.Empty(t, relaycommon.PeekClaudeSanitizeAudit(c).Map())
}
