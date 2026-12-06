package model

import "testing"

const (
	benchLogOtherFull = `{"billing_mode":"tiered_expr","billing_source":"wallet","cache_ratio":0.1,"cache_tokens":1200,"completion_ratio":5,"frt":420,"group_ratio":1,"matched_tier":"standard","model_price":0,"model_ratio":1.5,"request_path":"/v1/messages","stream_status":{"end_reason":"done","received_frames":142,"response_status":"completed","sent_frames":142,"status":"ok"},"tier_prices":{"per_million":{"c":15,"cc":3.75,"cr":0.3,"p":3},"unit":"token"},"user_group_ratio":1,"admin_info":{"expr_b64":"bGVuIDw9IDIwMDAwMCA/IHRpZXIoInN0YW5kYXJkIiwgcCAqIDMgKyBjICogMTUp","use_channel":["ch-1"],"user_agent":"claude-cli/1.0"},"root_info":{"upstream_request_id":"req_abc123"}}`
	benchLogOtherAdminClean = `{"billing_mode":"tiered_expr","billing_source":"wallet","cache_ratio":0.1,"cache_tokens":1200,"completion_ratio":5,"frt":420,"group_ratio":1,"matched_tier":"standard","model_price":0,"model_ratio":1.5,"request_path":"/v1/messages","stream_status":{"end_reason":"done","received_frames":142,"response_status":"completed","sent_frames":142,"status":"ok"},"admin_info":{"use_channel":["ch-1"],"user_agent":"claude-cli/1.0"}}`
)

func BenchmarkFormatLogOtherJSON_User(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = formatLogOtherJSON(benchLogOtherFull, logOtherVisibilityUser)
	}
}

func BenchmarkFormatLogOtherJSON_AdminClean(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = formatLogOtherJSON(benchLogOtherAdminClean, logOtherVisibilityAdmin)
	}
}

func BenchmarkFormatLogOtherJSON_AdminWithRoot(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = formatLogOtherJSON(benchLogOtherFull, logOtherVisibilityAdmin)
	}
}
