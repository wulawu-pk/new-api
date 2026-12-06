package helper

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

var (
	benchChatCleanChunk = []byte(`{"id":"chatcmpl-9f8e7d6c5b4a","object":"chat.completion.chunk","created":1735000000,"model":"gpt-4o-2024-11-20","system_fingerprint":"fp_abc123","choices":[{"index":0,"delta":{"content":"Hello, world! This is a typical streaming token chunk."},"logprobs":null,"finish_reason":null}]}`)
	benchChatDirtyChunk = []byte(`{"id":"resp_9f8e7d6c5b4a","object":"chat.completion.chunk","created":1735000000,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":209,"completion_tokens":397,"total_tokens":606,"input_tokens":209,"output_tokens":397,"claude_cache_creation_5_m_tokens":0}}`)
	benchChatLargeBody  = []byte(`{"id":"chatcmpl-large123456","object":"chat.completion","created":1735000000,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"` + strings.Repeat("The quick brown fox jumps over the lazy dog. ", 160) + `"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1200,"completion_tokens":1600,"total_tokens":2800,"prompt_tokens_details":{"cached_tokens":512,"audio_tokens":0},"completion_tokens_details":{"reasoning_tokens":200,"audio_tokens":0}}}`)

	benchClaudeCleanDelta   = []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"The quick brown fox"}}`)
	benchClaudeMessageStart = []byte(`{"type":"message_start","message":{"id":"resp_01XFDUDYJgAACzvnptvVoYEL","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-5","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1024,"output_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":512,"billing_usage":{"secret":1}}}}`)
	benchClaudeMessageDelta = []byte(`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":1024,"output_tokens":256,"output_tokens_details":{"thinking_tokens":42,"private":1},"cache_creation_input_tokens":0,"cache_read_input_tokens":512,"billing_usage":{"secret":1}}}`)
)

func BenchmarkNormalizeChatCompletion_CleanChunk(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NormalizeChatCompletion(benchChatCleanChunk)
	}
}

func BenchmarkNormalizeChatCompletion_DirtyChunk(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NormalizeChatCompletion(benchChatDirtyChunk)
	}
}

func BenchmarkNormalizeChatCompletion_LargeNonStream(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NormalizeChatCompletion(benchChatLargeBody)
	}
}

func BenchmarkSanitizeCompatibleChatUsage_CleanChunk(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeCompatibleChatUsage(benchChatCleanChunk, nil)
	}
}

func BenchmarkSanitizeCompatibleChatUsage_DirtyUsage(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeCompatibleChatUsage(benchChatDirtyChunk, nil)
	}
}

func BenchmarkSanitizeChatUsageBytes_CleanChunk(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeChatUsageBytes(benchChatCleanChunk)
	}
}

func BenchmarkSanitizeChatUsageBytes_DirtyUsage(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = SanitizeChatUsageBytes(benchChatDirtyChunk)
	}
}

func BenchmarkNormalizeClaudeMessageID_CleanDelta(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NormalizeClaudeMessageID(benchClaudeCleanDelta)
	}
}

func BenchmarkNormalizeClaudeMessageID_MessageStart(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = NormalizeClaudeMessageID(benchClaudeMessageStart)
	}
}

func BenchmarkClaudeUsageForClient_CleanDelta(b *testing.B) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ClaudeUsageForClient(c, benchClaudeCleanDelta)
	}
}

func BenchmarkClaudeUsageForClient_MessageDelta(b *testing.B) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ClaudeUsageForClient(c, benchClaudeMessageDelta)
	}
}

func BenchmarkStreamScannerHandler_100Chunks(b *testing.B) {
	gin.SetMode(gin.TestMode)
	prevWriter := gin.DefaultWriter
	gin.DefaultWriter = io.Discard
	b.Cleanup(func() { gin.DefaultWriter = prevWriter })
	var sb strings.Builder
	for i := 0; i < 100; i++ {
		sb.WriteString("event: content_block_delta\n")
		sb.WriteString("data: ")
		sb.Write(benchClaudeCleanDelta)
		sb.WriteString("\n\n")
	}
	sb.WriteString("data: [DONE]\n\n")
	streamPayload := sb.String()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(streamPayload)),
		}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{},
			DisablePing: true,
		}
		StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
			_ = len(data)
		})
	}
}
