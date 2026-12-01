package helper

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnsureChatCachedTokens(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"missing details", ` { "object":"chat.completion", "usage" : { "total_tokens":9007199254740993, "n":1e2 }, "text":"\u4e2d" } `, ` { "object":"chat.completion", "usage" : {"prompt_tokens_details":{"cached_tokens":0}, "total_tokens":9007199254740993, "n":1e2 }, "text":"\u4e2d" } `},
		{"missing count on chunk", `{"object":"chat.completion.chunk","usage":{"prompt_tokens_details":{ "audio_tokens" : 2 }}}`, `{"object":"chat.completion.chunk","usage":{"prompt_tokens_details":{"cached_tokens":0, "audio_tokens" : 2 }}}`},
		{"empty usage", `{"object":"chat.completion","usage":{ }}`, `{"object":"chat.completion","usage":{"prompt_tokens_details":{"cached_tokens":0} }}`},
		{"empty details", `{"object":"chat.completion","usage":{"prompt_tokens_details":{ }}}`, `{"object":"chat.completion","usage":{"prompt_tokens_details":{"cached_tokens":0 }}}`},
		{"null details becomes object", `{"object":"chat.completion","usage":{"prompt_tokens_details" : null }}`, `{"object":"chat.completion","usage":{"prompt_tokens_details" : {"cached_tokens":0} }}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(tc.input)
			got := EnsureChatCachedTokens(input)
			require.Equal(t, tc.want, string(got))
			require.Equal(t, tc.input, string(input))
			require.Equal(t, got, EnsureChatCachedTokens(got))
		})
	}
	for _, input := range []string{
		`{"object":"chat.completion","usage":{"prompt_tokens_details":{"cached_tokens" : 1e2}}}`,
		`{"object":"chat.completion.chunk","usage":null}`, `{"object":"chat.completion","usage":[]}`,
		`{"object":"chat.completion","nested":{"usage":{}}}`,
		`{"object":"response","usage":{}}`, `{"type":"message","usage":{}}`,
		`{"object":"chat.completion","usage":{}`, `{"object":"chat.completion","usage":{}} null`,
		`[{"object":"chat.completion","usage":{}}]`, `null`, ``,
	} {
		require.Equal(t, input, string(EnsureChatCachedTokens([]byte(input))))
	}
}

func TestNormalizeChatCompletionUsageBeforeID(t *testing.T) {
	input := `{"usage":{},"usage":{"prompt_tokens_details":null},"id":"resp_abc","object":"chat.completion.chunk"}`
	want := `{"usage":{"prompt_tokens_details":{"cached_tokens":0}},"usage":{"prompt_tokens_details":{"cached_tokens":0}},"id":"chatcmpl-abc","object":"chat.completion.chunk"}`
	got := NormalizeChatCompletion([]byte(input))
	require.Equal(t, want, string(got))
	require.Equal(t, got, NormalizeChatCompletion(got))
}
