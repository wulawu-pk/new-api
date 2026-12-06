package claude

import (
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

var (
	benchClaudeStreamTextDelta = []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello world, this is a streamed Claude token."}}`)
	benchClaudeStreamMsgStart  = []byte(`{"type":"message_start","message":{"id":"msg_01abc","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1200,"output_tokens":1,"cache_creation_input_tokens":0,"cache_read_input_tokens":600,"iterations":[{"input_tokens":1200,"output_tokens":1,"type":"message"}]}},"provider_usage":{"provider":"kiro","credits":0.01}}`)
	benchClaudeStreamMsgDelta  = []byte(`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":1200,"output_tokens":340,"output_tokens_details":{"thinking_tokens":80,"xpv_detail":1},"cache_creation_input_tokens":0,"cache_read_input_tokens":600,"billing_usage":{"x":1}},"provider_usage":{"provider":"kiro","credits":0.0442}}`)
	benchClaudeLargeMessage    = []byte(`{"id":"msg_01abc","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"thinking","thinking":"` + strings.Repeat("Let me analyze this step by step. ", 80) + `","signature":"` + testClaudeSignature + `"},{"type":"text","text":"` + strings.Repeat("Here is the comprehensive answer. ", 100) + `"},{"type":"tool_use","id":"toolu_01","name":"read_file","input":{"path":"/src/main.go"},"caller":{"type":"direct","secret":"x"}}],"stop_reason":"tool_use","stop_sequence":null,"stop_details":null,"container":{"id":"cont_1","expires_at":"2026-12-01T00:00:00Z","xpv":1,"skills":[{"type":"anthropic","skill_id":"s1","version":"v1","xpv":2}]},"diagnostics":{"cache_miss_reason":{"type":"messages_changed","cache_missed_input_tokens":42}},"xpv_private_flag":true,"usage":{"input_tokens":1296008,"output_tokens":640,"output_tokens_details":{"thinking_tokens":420,"xpv_detail":1},"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":12},"cache_creation_input_tokens":0,"cache_read_input_tokens":45018,"inference_geo":"global","service_tier":"standard","speed":"standard","iterations":[{"input_tokens":1296008,"output_tokens":640,"type":"message"}]},"provider_usage":{"provider":"example","credits":0.0062}}`)
)

func BenchmarkProjectClaudeStreamFrame_TextDeltaClean(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	plan := NewClaudeStreamPlan()
	_, _ = ProjectClaudeStreamFrame([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`), ClaudeProjectOptions{}, audit, plan)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ProjectClaudeStreamFrame(benchClaudeStreamTextDelta, ClaudeProjectOptions{}, audit, plan)
	}
}

func BenchmarkProjectClaudeStreamFrame_MessageStart(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	plan := NewClaudeStreamPlan()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ProjectClaudeStreamFrame(benchClaudeStreamMsgStart, ClaudeProjectOptions{}, audit, plan)
	}
}

func BenchmarkProjectClaudeStreamFrame_MessageDelta(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	plan := NewClaudeStreamPlan()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ProjectClaudeStreamFrame(benchClaudeStreamMsgDelta, ClaudeProjectOptions{}, audit, plan)
	}
}

func BenchmarkProjectClaudeMessage_Large(b *testing.B) {
	audit := relaycommon.NewResponsesSanitizeAudit()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ProjectClaudeMessage(benchClaudeLargeMessage, audit)
	}
}
