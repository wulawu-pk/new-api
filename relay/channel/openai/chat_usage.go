package openai

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func isCompatibleChat(info *relaycommon.RelayInfo) bool {
	return info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions
}

func writeChatStreamObject(c *gin.Context, info *relaycommon.RelayInfo, response *dto.ChatCompletionsStreamResponse, upstream string) error {
	if response.Usage == nil || !isCompatibleChat(info) {
		return helper.ObjectData(c, response)
	}
	body, err := common.Marshal(response)
	if err != nil {
		return err
	}
	body, err = formattedChatBody(c, body, common.StringToByteSlice(upstream), false)
	if err != nil {
		return err
	}
	return helper.StringData(c, string(body))
}

func cleanChatBody(c *gin.Context, body []byte) []byte {
	return helper.SanitizeCompatibleChatUsage(body, func(name string) {
		relaycommon.GetChatSanitizeAudit(c).AddDroppedField(name)
	})
}

// Use the projected upstream object in formatted replies: the billing DTO
// cannot represent every public field (e.g. prompt_cache_miss_tokens).
func formattedChatBody(c *gin.Context, body, upstream []byte, estimated bool) ([]byte, error) {
	usage := gjson.GetBytes(cleanChatBody(c, upstream), "usage")
	if !usage.IsObject() {
		return cleanChatBody(c, body), nil
	}
	public := usage.Raw
	if estimated {
		// The existing fallback owns these three counts. Other public counts
		// still belong to the upstream, including explicitly reported zeros.
		counts := gjson.GetBytes(body, "usage")
		for _, key := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
			var err error
			public, err = sjson.SetRaw(public, key, counts.Get(key).Raw)
			if err != nil {
				return nil, err
			}
		}
	}
	return sjson.SetRawBytes(body, "usage", []byte(public))
}
