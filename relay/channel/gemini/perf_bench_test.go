package gemini

import (
	"strings"
	"testing"
)

var (
	benchGeminiStreamClean = []byte(`{"candidates":[{"content":{"parts":[{"text":"Hello world, this is a Gemini streaming chunk."}],"role":"model"},"index":0}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":15,"totalTokenCount":135},"modelVersion":"models/gemini-2.5-pro","responseId":"resp_gemini_001"}`)
	benchGeminiStreamDirty = []byte(`{"candidates":[{"content":{"parts":[{"text":"Hello world, this is a Gemini streaming chunk.","thoughtSignature":"EssDCsgD"}],"role":"model"},"index":0}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":15,"totalTokenCount":135,"unit":"billing_units"},"modelVersion":"models/gemini-2.5-pro","turnToken":"v1_x","billing_usage":{"input_tokens":120,"unit":"billing_units"}}`)
	benchGeminiLargeBody   = []byte(`{"candidates":[{"content":{"parts":[{"text":"` + strings.Repeat("Gemini detailed explanation of distributed consensus protocols. ", 100) + `","thoughtSignature":"EssDCsgD"},{"functionCall":{"name":"read_file","args":{"path":"/a/b.go","limit":100}},"thoughtSignature":"Zm9v"}],"role":"model"},"finishReason":"STOP","index":0,"safetyRatings":[{"category":"HARM_CATEGORY_HATE_SPEECH","probability":"NEGLIGIBLE"},{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"NEGLIGIBLE"}]}],"usageMetadata":{"promptTokenCount":900,"candidatesTokenCount":1200,"totalTokenCount":2500,"thoughtsTokenCount":400,"promptTokensDetails":[{"modality":"TEXT","tokenCount":900}],"unit":"billing_units"},"modelVersion":"models/gemini-2.5-pro","responseId":"uH4Ia9_qEPDS0_gP9sGs-QU","turnToken":"v1_Chd1bjRJYTlP","billing_usage":{"input_tokens":900,"output_tokens":1600,"total_tokens":2500,"unit":"billing_units"}}`)
)

func BenchmarkPrepareGeminiDocument_CleanChunk(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = prepareGeminiDocument(benchGeminiStreamClean)
	}
}

func BenchmarkSanitizeNativeGemini_StreamChunkClean(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = sanitizeNativeGemini(benchGeminiStreamClean, false)
	}
}

func BenchmarkSanitizeNativeGemini_StreamChunkDirty(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = sanitizeNativeGemini(benchGeminiStreamDirty, false)
	}
}

func BenchmarkSanitizeNativeGeminiBody_Large(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = sanitizeNativeGeminiBody(benchGeminiLargeBody)
	}
}
