package openai

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Project protocol errors after diagnostics have observed the original frame.
func publicStreamError(c *gin.Context, payload []byte) []byte {
	if !bytes.Contains(payload, []byte("error")) && !bytes.Contains(payload, []byte(`\u`)) {
		return payload
	}
	typ := gjson.GetBytes(payload, "type").String()
	nested := gjson.GetBytes(payload, "error")
	responseErr := gjson.GetBytes(payload, "response.error")
	isError := typ == "error" || typ == "upstream_error" || typ == "response.error"
	if !isError && nested.Type == gjson.Null && responseErr.Type == gjson.Null {
		return payload
	}
	status := int(gjson.GetBytes(payload, "status").Int())
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	upstream := types.WithOpenAIError(types.OpenAIError{Type: "api_error"}, status)
	upstream.MarkUpstream()
	if err := i18n.Init(); err != nil {
		return nil
	}
	masked := service.PublicUpstreamError(c, upstream)
	public := masked.ToOpenAIError()
	details := map[string]any{"code": public.Code, "message": public.Message}
	if responseErr.Type != gjson.Null {
		payload, _ = sjson.SetBytes(payload, "response.error", details)
		if !isError && nested.Type == gjson.Null {
			return payload
		}
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(payload, &fields) != nil {
		return nil
	}
	for key := range fields {
		switch key {
		case "type", "sequence_number", "event_id", "stream_id", "response_id":
		case "status":
			if gjson.GetBytes(payload, "status").Type != gjson.Number {
				delete(fields, key)
			} else {
				fields[key], _ = common.Marshal(masked.StatusCode)
			}
		default:
			delete(fields, key)
		}
	}
	if nested.Type != gjson.Null {
		details["type"] = public.Type
		fields["error"], _ = common.Marshal(details)
	} else {
		fields["message"], _ = common.Marshal(public.Message)
		fields["code"], _ = common.Marshal(public.Code)
	}
	result, _ := common.Marshal(fields)
	return result
}
