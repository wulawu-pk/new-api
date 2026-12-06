package openai

import (
	"bytes"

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

var (
	kwNativeFinishReason = []byte("native_finish_reason")
	kwEscU               = []byte(`\u`)
)

func isCompatibleChat(info *relaycommon.RelayInfo) bool {
	return info.ChannelMeta != nil && info.ChannelType == constant.ChannelTypeOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions
}

func writeChatStreamObject(c *gin.Context, info *relaycommon.RelayInfo, response *dto.ChatCompletionsStreamResponse, upstream string) error {
	if !isCompatibleChat(info) {
		return helper.ObjectData(c, response)
	}
	// The typed stream choices already omit the field. Inspect the upstream
	// choices for the audit even on chunks without usage.
	source := cleanChatChoices(c, common.StringToByteSlice(upstream))
	if response.Usage == nil {
		return helper.ObjectData(c, response)
	}
	body, err := common.Marshal(response)
	if err != nil {
		return err
	}
	body, err = formattedChatBody(c, body, source, false)
	if err != nil {
		return err
	}
	return helper.StringData(c, string(helper.NormalizeChatCompletion(body)))
}

// Splice only affected choice objects into the wire copy. Walk each choices
// array (including duplicate JSON members) and leave nested messages alone.
func cleanChatChoices(c *gin.Context, body []byte) []byte {
	const field = "native_finish_reason"
	if !bytes.Contains(body, kwNativeFinishReason) && !bytes.Contains(body, kwEscU) {
		return body
	}
	if !helper.ValidJSONBytes(body) {
		return body
	}
	rootStart := helper.SkipJSONWS(body, 0)
	if rootStart >= len(body) || body[rootStart] != '{' {
		return body
	}
	var out []byte
	start := 0
	_, _ = helper.JSONObjectEach(body, rootStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if body[vStart] != '[' || !helper.JSONKeyEquals(body, kStart, kEnd, kEsc, "choices") {
			return true
		}
		_, _ = helper.JSONArrayEach(body, vStart, func(_ int, cStart, cEnd int) bool {
			if body[cStart] != '{' {
				return true
			}
			choiceSlice := body[cStart:cEnd]
			if !bytes.Contains(choiceSlice, kwNativeFinishReason) && !bytes.Contains(choiceSlice, kwEscU) {
				return true
			}
			hasField := false
			_, _ = helper.JSONObjectEach(body, cStart, func(ckStart, ckEnd int, ckEsc bool, _, _ int) bool {
				if helper.JSONKeyEquals(body, ckStart, ckEnd, ckEsc, field) {
					hasField = true
					return false
				}
				return true
			})
			if !hasField {
				return true
			}
			relaycommon.GetChatSanitizeAudit(c).AddDroppedField(field)
			if out == nil {
				out = make([]byte, 0, len(body))
			}
			out = append(out, body[start:cStart]...)
			out = append(out, '{')
			begin := len(out)
			_, _ = helper.JSONObjectEach(body, cStart, func(ckStart, ckEnd int, ckEsc bool, cvStart, cvEnd int) bool {
				if helper.JSONKeyEquals(body, ckStart, ckEnd, ckEsc, field) {
					return true
				}
				if len(out) > begin {
					out = append(out, ',')
				}
				out = append(out, body[ckStart:ckEnd]...)
				out = append(out, ':')
				out = append(out, body[cvStart:cvEnd]...)
				return true
			})
			out = append(out, '}')
			start = cEnd
			return true
		})
		return true
	})
	if out == nil {
		return body
	}
	return append(out, body[start:]...)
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
