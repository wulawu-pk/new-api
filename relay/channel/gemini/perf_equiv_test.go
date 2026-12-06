package gemini

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiPerfEquivalenceBoundaries(t *testing.T) {
	t.Run("prepareGeminiDocument zero-alloc clean path and snake_case normalization", func(t *testing.T) {
		clean := []byte(`{"candidates":[{"content":{"parts":[{"text":"你好"}],"role":"model"},"index":0}],"modelVersion":"models/gemini-2.5-pro"}`)
		out, err := prepareGeminiDocument(clean)
		require.Nil(t, err)
		require.Same(t, &clean[0], &out[0])
		assert.Zero(t, testing.AllocsPerRun(50, func() {
			_, _ = prepareGeminiDocument(clean)
		}))

		snake := []byte(`{"candidates":[{"content":{"parts":[{"text":"hi","thought_signature":"sig"}],"role":"model"}}],"usage_metadata":{"prompt_token_count":10,"total_token_count":15},"billing_usage":{"input_tokens":10}}`)
		norm, err := prepareGeminiDocument(snake)
		require.Nil(t, err)
		assert.Contains(t, string(norm), `"thoughtSignature":"sig"`)
		assert.Contains(t, string(norm), `"usageMetadata"`)
		assert.Contains(t, string(norm), `"promptTokenCount":10`)
		assert.Contains(t, string(norm), `"input_tokens":10`)
	})

	t.Run("prepareGeminiDocument rejects case-collision and invalid JSON", func(t *testing.T) {
		for _, bad := range []string{
			`{"candidates":[],"Candidates":[]}`,
			`{"usageMetadata":{},"usage_metadata":{}}`,
			`{"candidates":[{`,
			`[1,2,3]`,
		} {
			_, err := prepareGeminiDocument([]byte(bad))
			require.NotNil(t, err, bad)
		}
	})

	t.Run("sanitizeNativeGemini handles snake_case duplicates invalid JSON and blockReason", func(t *testing.T) {
		in := []byte(`{"candidates":[{"content":{"parts":[{"text":"ok","thought_signature":"s1","thoughtSignature":"s2"}],"role":"model"},"index":0}],"prompt_feedback":{"block_reason":"CUSTOM_INTERNAL"},"usage_metadata":{"prompt_token_count":5,"unit":"credits"},"billing_usage":{"x":1}}`)
		out := sanitizeNativeGeminiBody(in)
		assert.JSONEq(t, `{"candidates":[{"content":{"parts":[{"text":"ok","thoughtSignature":"s1"}],"role":"model"},"index":0}],"promptFeedback":{"blockReason":"OTHER"},"usageMetadata":{"promptTokenCount":5}}`, string(out))

		bad := []byte(`{"candidates":[`)
		assert.Equal(t, bad, sanitizeNativeGeminiBody(bad))
	})
}
