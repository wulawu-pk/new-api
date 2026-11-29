package helper

import (
	"testing"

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
		{`{"usage":null,"us\u0061ge":{"private":3}}`, `{"usage":null,"us\u0061ge":{}}`},
	} {
		require.Equal(t, tc.want, string(SanitizeCompatibleChatUsage([]byte(tc.in), nil)))
	}
	for _, baseline := range []string{"", `{"usage":`, `{"id":1}`, ` { "usage" : null } `, `{"usage":[1]}`, ` { "usage" : { "prompt_tokens": 0, "total_tokens": 1e2 } } `} {
		require.Equal(t, baseline, string(SanitizeCompatibleChatUsage([]byte(baseline), func(key string) { t.Fatalf("unexpected drop: %s", key) })))
	}
}

func TestWireUsageSchema(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		clean           func([]byte) []byte
	}{
		{"nested chat", `{"id":"p","usage":{"total_tokens":9007199254740993,"cost":3,"prompt_tokens_details":{"cached_tokens":-1,"cache_write_tokens":1,"cache_creation_input_tokens":2,"cached_creation_tokens":3,"cached_tokens_details":{"audio_tokens":1e2,"private":1}},"completion_tokens_details":{"rejected_prediction_tokens":0,"private":3}},"usage":{"cost":4}}`, `{"id":"p","usage":{"total_tokens":9007199254740993,"prompt_tokens_details":{"cached_tokens":-1,"cache_write_tokens":1,"cache_creation_input_tokens":2,"cached_creation_tokens":3,"cached_tokens_details":{"audio_tokens":1e2}},"completion_tokens_details":{"rejected_prediction_tokens":0}}}`, SanitizeChatUsageBytes},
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
