package openai

import (
	"fmt"
	"slices"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func TestResponsesKeepAliveMarker(t *testing.T) {
	for _, tc := range []struct {
		name, id, delta string
		drop            bool
	}{
		{"marked empty", "SSE-Keep-Alive", "", true},
		{"marked nonempty", "SSE-Keep-Alive", "hello", true},
		{"ordinary", "msg_abc", "hello", false},
		{"legal empty", "msg_abc", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := fmt.Sprintf(`{"type":"response.output_text.delta","item_id":%q,"output_index":0,"content_index":0,"delta":%q}`, tc.id, tc.delta)
			audit := relaycommon.NewResponsesSanitizeAudit()
			got := sanitizeResponseRoot([]byte(frame), "event", nil, audit)
			if tc.drop {
				if got != nil {
					t.Errorf("marked frame not dropped: %s", got)
				}
				frames, _ := audit.Map()["dropped_frames"].([]string)
				if !slices.Equal(frames, []string{"SSE-Keep-Alive"}) {
					t.Errorf("dropped_frames = %v, want [SSE-Keep-Alive]", frames)
				}
			} else if string(got) != frame || audit.Map() != nil {
				t.Errorf("legal frame changed: got %s, audit %v", got, audit.Map())
			}
		})
	}
}
