package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFormatLogOtherJSONFastMatchesSlow(t *testing.T) {
	inputs := []string{
		``,
		`{}`,
		`null`,
		`[]`,
		`"string"`,
		`123`,
		`{invalid`,
		benchLogOtherFull,
		benchLogOtherAdminClean,
		`{"public_id":9007199254740993,"admin_info":{"x":1},"root_info":{"y":2},"audit_info":{"z":3}}`,
		`{"public_id":1,"stream_status":{"status":"ok","end_reason":"done","internal_err":"secret","received_frames":10}}`,
		`{"public_id":1,"stream_status":"not-an-object"}`,
		`{"public_id":1,"stream_status":null}`,
		`{"violation_fee":true,"base_amount":10,"group_ratio":2,"violation_fee_code":"V1","keep":1}`,
		`{"reject_reason":"policy","admin_info":{"existing":1},"root_info":{"r":1}}`,
		`{"reject_reason":"policy","admin_info":null}`,
		`{"a":1,"a":2,"admin_info":{"x":1}}`,
		`{"admin_\u0069nfo":{"secret":1},"ok":true}`,
		`{"root_\u0069nfo":{"secret":1},"ok":true}`,
		`{"channel_id":5,"channel_name":"c","expr_b64":"abc","request_rules":[],"response_model":"m","ok":"你好🌍"}`,
		`{"ok":true,"bad":{invalid}}`,
	}

	visibilities := []logOtherVisibility{
		logOtherVisibilityUser,
		logOtherVisibilityAdmin,
		logOtherVisibilityRoot,
	}

	for _, vis := range visibilities {
		for _, in := range inputs {
			got := formatLogOtherJSON(in, vis)
			want := formatLogOtherJSONSlow(in, vis)
			if want == "" || want == "null" || want == in || (len(want) > 0 && want[0] != '{') {
				assert.Equal(t, want, got, "vis=%d in=%q", vis, in)
			} else {
				assert.JSONEq(t, want, got, "vis=%d in=%q", vis, in)
			}
		}
	}
}
