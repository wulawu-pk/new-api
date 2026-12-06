package claude

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudePerfEquivalenceBoundaries(t *testing.T) {
	t.Run("clean text_delta fast path returns original slice with zero allocs", func(t *testing.T) {
		plan := NewClaudeStreamPlan()
		_, ok := ProjectClaudeStreamFrame([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`), ClaudeProjectOptions{}, nil, plan)
		require.True(t, ok)

		frame := []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"你好世界"}}`)
		out, ok := ProjectClaudeStreamFrame(frame, ClaudeProjectOptions{}, nil, plan)
		require.True(t, ok)
		require.Same(t, &frame[0], &out[0])
		assert.Zero(t, testing.AllocsPerRun(50, func() {
			_, _ = ProjectClaudeStreamFrame(frame, ClaudeProjectOptions{}, nil, plan)
		}))
	})

	t.Run("duplicate keys in delta and escaped keys do not bypass fast path", func(t *testing.T) {
		plan := NewClaudeStreamPlan()
		_, ok := ProjectClaudeStreamFrame([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`), ClaudeProjectOptions{}, nil, plan)
		require.True(t, ok)

		audit := relaycommon.NewResponsesSanitizeAudit()
		dupFrame := []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a","text":"b","priv\u0061te":1}}`)
		out, ok := ProjectClaudeStreamFrame(dupFrame, ClaudeProjectOptions{}, audit, plan)
		require.True(t, ok)
		assert.JSONEq(t, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a"}}`, string(out))
		assert.Contains(t, audit.Map()["dropped_fields"], "delta.text_delta.private")
	})

	t.Run("remapped index rewrites clean delta", func(t *testing.T) {
		plan := NewClaudeStreamPlan()
		_, ok := ProjectClaudeStreamFrame([]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"private_block"}}`), ClaudeProjectOptions{}, nil, plan)
		require.False(t, ok)
		_, ok = ProjectClaudeStreamFrame([]byte(`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`), ClaudeProjectOptions{}, nil, plan)
		require.True(t, ok)

		out, ok := ProjectClaudeStreamFrame([]byte(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ok"}}`), ClaudeProjectOptions{}, nil, plan)
		require.True(t, ok)
		assert.JSONEq(t, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`, string(out))
	})

	t.Run("invalid JSON passes through unchanged", func(t *testing.T) {
		bad := []byte(`{"type":"message","content":[`)
		assert.Equal(t, bad, ProjectClaudeMessage(bad, nil))
		out, ok := ProjectClaudeStreamFrame(bad, ClaudeProjectOptions{}, nil, nil)
		assert.True(t, ok)
		assert.Equal(t, bad, out)
	})
}
