package helper

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaudeMessageIDForClient(t *testing.T) {
	check := func(t *testing.T, raw, want string) {
		t.Helper()
		input := []byte(raw)
		got := NormalizeClaudeMessageID(input)
		require.Equal(t, want, string(got))
		require.Equal(t, raw, string(input))
		require.Equal(t, got, NormalizeClaudeMessageID(got))
	}
	for shapeName, shape := range map[string]string{
		"message": ` { "type":"message", "content":[{"id":"toolu_1","text":"\u0061"}], "n":1e2,"n":2, "id" : %s } `,
		"start":   ` { "type":"message_start","id":"resp_outer", "message" : {"id" : %s, "nested":{"id":"resp_nested"}} } `,
	} {
		for _, tc := range []struct{ id, want string }{
			{`"resp_abc"`, `"msg_abc"`}, {`"chatcmpl-abc"`, `"msg_abc"`}, {`"chatcmpl_abc"`, `"msg_abc"`},
			{`"msg-abc"`, `"msg_abc"`}, {`"abc"`, `"msg_abc"`}, {`"resp_msg-abc"`, `"msg_msg-abc"`},
			{`"resp_"`, `"msg_resp_"`}, {`"msg_abc"`, `"msg_abc"`}, {`"msg\u005fabc"`, `"msg\u005fabc"`},
			{`"\u0072esp_a\"b"`, `"msg_a\"b"`}, {`""`, `""`}, {`null`, `null`}, {`17`, `17`},
		} {
			t.Run(fmt.Sprintf("%s/%s", shapeName, tc.id), func(t *testing.T) { check(t, fmt.Sprintf(shape, tc.id), fmt.Sprintf(shape, tc.want)) })
		}
	}
	for _, typ := range []string{"message_delta", "content_block_start", "content_block_delta", "content_block_stop", "message_stop", "error", "response.created"} {
		raw := fmt.Sprintf(`{"type":%q,"id":"resp_a","message":{"id":"resp_b"}}`, typ)
		check(t, raw, raw)
	}
	for _, raw := range []string{``, `null`, `[{"type":"message","id":"resp_a"}]`, `{"type":"message","id":"resp_a"`, `{"type":"message","id":"resp_a"} null`, `{"type":"message"}`, `{"type":"message_start","id":"resp_a"}`, `{"object":"response","id":"resp_a"}`, `{"object":"chat.completion","id":"chatcmpl-a"}`} {
		check(t, raw, raw)
	}
	check(t, `{"id":"resp_a","type":"message","i\u0064":"chatcmpl-b"}`, `{"id":"msg_a","type":"message","i\u0064":"msg_b"}`)
}

func TestClaudeClientNormalizesMessageID(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"type":"message","id":"resp_abc"}`, `{"type":"message","id":"msg_abc"}`},
		{`{"type":"message_start","message":{"id":"resp_abc"}}`, `{"type":"message_start","message":{"id":"msg_abc"}}`},
	} {
		require.Equal(t, tc.want, string(ClaudeUsageForClient(nil, []byte(tc.raw))))
	}
}
