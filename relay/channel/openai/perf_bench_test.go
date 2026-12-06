package openai

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
)

var (
	benchResponsesScalarDelta = []byte(`{"type":"response.output_text.delta","sequence_number":42,"item_id":"msg_0123456789abcdef","output_index":0,"content_index":0,"delta":"Hello world, streaming token!","obfuscation":"abc123"}`)
	benchResponsesCompleted   = []byte(`{"type":"response.completed","sequence_number":99,"response":{"id":"resp_0123456789","object":"response","created_at":1735000000,"completed_at":1735000005,"status":"completed","model":"gpt-5","output":[{"id":"rs_1","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"Thinking..."}],"encrypted_content":"gAAAAAB..."},{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + strings.Repeat("The answer is 42. ", 60) + `","annotations":[{"type":"url_citation","url":"https://example.com","title":"Example","start_index":0,"end_index":10,"private_field":1}]}],"phase":"final"}],"usage":{"input_tokens":1500,"output_tokens":400,"total_tokens":1900,"input_tokens_details":{"cached_tokens":1000,"cache_write_tokens":200},"output_tokens_details":{"reasoning_tokens":150},"cost":0.012},"billing_usage":{"secret":1}}}`)
	benchResponsesNonStream   = []byte(`{"id":"resp_0123456789","object":"response","created_at":1735000000,"completed_at":1735000005,"status":"completed","model":"gpt-5","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"` + strings.Repeat("Detailed technical explanation of Go runtime scheduling and memory allocation. ", 100) + `","annotations":[]}]}],"usage":{"input_tokens":2500,"output_tokens":1200,"total_tokens":3700,"input_tokens_details":{"cached_tokens":1000},"output_tokens_details":{"reasoning_tokens":300},"cost":0.05},"private_meta":{"x":1}}`)
	benchEchoFields           = ExtractResponsesEchoFieldsFromBytes([]byte(`{"instructions":"You are helpful.","temperature":0.7,"top_p":1,"store":false,"metadata":{"trace":"1"}}`))

	benchChatCleanChunkStr   = `{"id":"chatcmpl-9f8e7d6c5b4a","object":"chat.completion.chunk","created":1735000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hello, world!"},"logprobs":null,"finish_reason":null}]}`
	benchChatCleanChunkBytes = []byte(benchChatCleanChunkStr)
	benchChatDirtyChoice     = []byte(`{"id":"chatcmpl-9f8e7d6c5b4a","object":"chat.completion.chunk","created":1735000000,"model":"grok-4","choices":[{"index":0,"delta":{},"finish_reason":"stop","native_finish_reason":"stop"}]}`)
	benchChatNonStreamLarge  = []byte(`{"id":"chatcmpl-large","object":"chat.completion","created":1735000000,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"` + strings.Repeat("The quick brown fox jumps over the lazy dog. ", 150) + `END_MARKER trailing text"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":500,"total_tokens":600}}`)
)

func BenchmarkSanitizeResponsesEvent_ScalarClean(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SanitizeResponsesEvent(benchResponsesScalarDelta, benchEchoFields, audit)
	}
}

func BenchmarkSanitizeResponsesEvent_CompletedNested(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SanitizeResponsesEvent(benchResponsesCompleted, benchEchoFields, audit)
	}
}

func BenchmarkSanitizeResponsesResponse_Large(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = SanitizeResponsesResponse(benchResponsesNonStream, benchEchoFields, audit)
	}
}

func BenchmarkCleanChatChoices_CleanChunk(b *testing.B) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cleanChatChoices(c, benchChatCleanChunkBytes)
	}
}

func BenchmarkCleanChatChoices_DirtyChunk(b *testing.B) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = cleanChatChoices(c, benchChatDirtyChoice)
	}
}

func BenchmarkChatStreamHotPath_CleanChunk(b *testing.B) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data := string(cleanChatBody(c, cleanChatChoices(c, common.StringToByteSlice(benchChatCleanChunkStr))))
		_ = string(helper.NormalizeChatCompletion([]byte(data)))
	}
}

func BenchmarkChatStopFilter_StreamChunk(b *testing.B) {
	stops := []string{"\n\nHuman:", "\n\nAssistant:", "<|endoftext|>", "STOP_NOW"}
	f := newChatStopFilter(stopTestInfo(stops))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = f.FilterChunk(benchChatCleanChunkStr)
	}
}

func BenchmarkTrimChatCompletionsBody_Large(b *testing.B) {
	stops := []string{"\n\nHuman:", "<|endoftext|>", "END_MARKER", "STOP_NOW"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = trimChatCompletionsBody(benchChatNonStreamLarge, stops)
	}
}
