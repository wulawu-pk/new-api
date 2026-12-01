package helper

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeChatCompletionID(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"responses prefix", `{"id":"resp_abc","object":"chat.completion"}`, `{"id":"chatcmpl-abc","object":"chat.completion"}`},
		{"message prefix", `{"object":"chat.completion.chunk","id":"msg_abc"}`, `{"object":"chat.completion.chunk","id":"chatcmpl-abc"}`},
		{"official prefix", ` { "object":"chat.completion", "id":"chatcmpl-abc" } `, ` { "object":"chat.completion", "id":"chatcmpl-abc" } `},
		{"unknown prefix", `{"id":"custom_abc","object":"chat.completion"}`, `{"id":"chatcmpl-custom_abc","object":"chat.completion"}`},
		{"strip once", `{"id":"resp_msg_abc","object":"chat.completion"}`, `{"id":"chatcmpl-msg_abc","object":"chat.completion"}`},
		{"official longest prefix", `{"id":"chatcmpl-resp_abc","object":"chat.completion.chunk"}`, `{"id":"chatcmpl-resp_abc","object":"chat.completion.chunk"}`},
		{"empty id", `{"id":"","object":"chat.completion"}`, `{"id":"chatcmpl-","object":"chat.completion"}`},
		{"responses API", ` { "id":"resp_abc", "object":"response" } `, ` { "id":"resp_abc", "object":"response" } `},
		{"responses event", `{"type":"response.completed","response":{"id":"resp_abc","object":"response"}}`, `{"type":"response.completed","response":{"id":"resp_abc","object":"response"}}`},
		{"duplicate ids", `{"object":"chat.completion","id":"chatcmpl-a","id":"resp_b","id":"msg_c"}`, `{"object":"chat.completion","id":"chatcmpl-a","id":"chatcmpl-b","id":"chatcmpl-c"}`},
		{"missing id", ` { "object":"chat.completion" } `, ` { "object":"chat.completion" } `},
		{"missing object", `{"id":"resp_abc"}`, `{"id":"resp_abc"}`},
		{"nested object", `{"id":"resp_abc","nested":{"object":"chat.completion"}}`, `{"id":"resp_abc","nested":{"object":"chat.completion"}}`},
		{"nested id", `{"object":"chat.completion","nested":{"id":"resp_abc"}}`, `{"object":"chat.completion","nested":{"id":"resp_abc"}}`},
		{"null id", `{"object":"chat.completion","id":null}`, `{"object":"chat.completion","id":null}`},
		{"numeric id", `{"object":"chat.completion","id":42}`, `{"object":"chat.completion","id":42}`},
		{"invalid JSON", `{"id":"resp_abc","object":"chat.completion"`, `{"id":"resp_abc","object":"chat.completion"`},
		{"trailing JSON", `{"id":"resp_abc","object":"chat.completion"} null`, `{"id":"resp_abc","object":"chat.completion"} null`},
		{"array", `[{"id":"resp_abc","object":"chat.completion"}]`, `[{"id":"resp_abc","object":"chat.completion"}]`},
		{"scalar", `"resp_abc"`, `"resp_abc"`},
		{"null", `null`, `null`},
		{"empty", ``, ``},
		{"escaped id", `{"id":"resp_\"a\\b\u0041","object":"chat.completion"}`, `{"id":"chatcmpl-\"a\\bA","object":"chat.completion"}`},
		{"escaped prefix", `{"id":"\u0072esp_abc","object":"chat.completion"}`, `{"id":"chatcmpl-abc","object":"chat.completion"}`},
		{"escaped official", `{"id":"chatcmpl\u002dabc","object":"chat.completion"}`, `{"id":"chatcmpl\u002dabc","object":"chat.completion"}`},
		{"surrounding bytes", " \n{ \"choices\" : [{\"id\":\"resp_nested\",\"content\":\"\\u4e2d\\n\"}], \"id\" : \"resp_abc\",\n \"object\":\"chat.completion\", \"usage\" : {\"total_tokens\":9007199254740993,\"n\":1e2} }\t\n", " \n{ \"choices\" : [{\"id\":\"resp_nested\",\"content\":\"\\u4e2d\\n\"}], \"id\" : \"chatcmpl-abc\",\n \"object\":\"chat.completion\", \"usage\" : {\"total_tokens\":9007199254740993,\"n\":1e2} }\t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(tc.input)
			got := NormalizeChatCompletionID(input)
			assert.Equal(t, tc.want, string(got))
			assert.Equal(t, tc.input, string(input), "input must remain unchanged")
			assert.Equal(t, got, NormalizeChatCompletionID(got), "normalization must be idempotent")
		})
	}
}

func TestNormalizeChatCompletionIDStream(t *testing.T) {
	for _, chunk := range []string{
		`{"id":"resp_stream","object":"chat.completion.chunk","choices":[{"delta":{"role":"assistant"}}]}`,
		`{"choices":[{"delta":{"content":"hello"}}],"object":"chat.completion.chunk","id":"resp_stream"}`,
		`{"id":"resp_stream","object":"chat.completion.chunk","choices":[],"usage":{"total_tokens":3}}`,
	} {
		got := NormalizeChatCompletionID([]byte(chunk))
		require.True(t, gjson.ValidBytes(got))
		assert.Equal(t, "chatcmpl-stream", gjson.GetBytes(got, "id").String())
	}
}
