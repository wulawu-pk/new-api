package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"

	"github.com/stretchr/testify/assert"
)

func TestClaudeFormatSupportedByChannel(t *testing.T) {
	// Gemini channels must not answer /v1/messages.
	assert.False(t, claudeFormatSupportedByChannel(constant.ChannelTypeGemini))
	// Everything that serves the Claude shape keeps working.
	for _, channelType := range []int{
		constant.ChannelTypeAnthropic,
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAws,
		constant.ChannelTypeDeepSeek,
	} {
		assert.True(t, claudeFormatSupportedByChannel(channelType), "channel type %d", channelType)
	}
}
