package openai

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIPerfEquivalenceBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("responses invalid JSON does not pollute audit", func(t *testing.T) {
		audit := relaycommon.NewResponsesSanitizeAudit()
		bad := []byte(`{"type":"response.completed","private_a":1,"response":{"id":"r1","bad":}`)
		out := SanitizeResponsesEvent(bad, benchEchoFields, audit)
		assert.Equal(t, bad, out)
		assert.Nil(t, audit.Map())

		badResp := []byte(`{"id":"r1","private_b":1,"output":[{]}`)
		outResp := SanitizeResponsesResponse(badResp, benchEchoFields, audit)
		assert.Equal(t, badResp, outResp)
		assert.Nil(t, audit.Map())
	})

	t.Run("responses escaped keys and keep-alive order", func(t *testing.T) {
		audit := relaycommon.NewResponsesSanitizeAudit()
		frame := []byte(`{"type":"response.output_text.delta","delta":"ok","item_\u0069d":"SSE-Keep-Alive"}`)
		assert.Nil(t, SanitizeResponsesEvent(frame, nil, audit))
		assert.Contains(t, audit.Map()["dropped_frames"], "SSE-Keep-Alive")

		audit2 := relaycommon.NewResponsesSanitizeAudit()
		reordered := []byte(`{"delta":"hi","type":"response.output_text.delta","private_key":1}`)
		got := SanitizeResponsesEvent(reordered, nil, audit2)
		assert.JSONEq(t, `{"delta":"hi","type":"response.output_text.delta"}`, string(got))
		assert.Contains(t, audit2.Map()["dropped_fields"], "private_key")
	})

	t.Run("cleanChatChoices unicode escape and duplicate choices", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		in := []byte(`{"choices":[{"index":0,"native_finish_reas\u006fn":"stop","delta":{"content":"a"}}],"choices":[{"index":1,"native_finish_reason":null,"delta":{"content":"b"}}]}`)
		got := cleanChatChoices(c, in)
		assert.NotContains(t, string(got), "native_finish_reason")
		assert.NotContains(t, string(got), `native_finish_reas\u006fn`)
		assert.Contains(t, string(got), `"content":"a"`)
		assert.Contains(t, string(got), `"content":"b"`)
	})

	t.Run("chatStopFilter escaped json and multi-choice", func(t *testing.T) {
		f := newChatStopFilter(stopTestInfo([]string{"\n\nHuman:", "STOP"}))
		require.NotNil(t, f)
		chunk := `{"choices":[{"index":0,"delta":{"content":"line1\n\nHuman:ignored"},"finish_reason":"length"},{"index":1,"delta":{"content":"second STOP tail"},"finish_reason":"length"}]}`
		out := f.FilterChunk(chunk)
		var parsed struct {
			Choices []struct {
				Delta        struct{ Content string } `json:"delta"`
				FinishReason string                   `json:"finish_reason"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &parsed))
		require.Len(t, parsed.Choices, 2)
		assert.Equal(t, "line1", parsed.Choices[0].Delta.Content)
		assert.Equal(t, "stop", parsed.Choices[0].FinishReason)
		assert.Equal(t, "second ", parsed.Choices[1].Delta.Content)
		assert.Equal(t, "stop", parsed.Choices[1].FinishReason)
	})

	t.Run("trimChatCompletionsBody escaped and unicode", func(t *testing.T) {
		body := []byte(`{"choices":[{"index":0,"message":{"content":"你好\n\nHuman:再见"},"finish_reason":"length"}]}`)
		out := trimChatCompletionsBody(body, []string{"\n\nHuman:", "END"})
		var parsed struct {
			Choices []struct {
				Message      struct{ Content string } `json:"message"`
				FinishReason string                   `json:"finish_reason"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal(out, &parsed))
		assert.Equal(t, "你好", parsed.Choices[0].Message.Content)
		assert.Equal(t, "stop", parsed.Choices[0].FinishReason)
	})
}
