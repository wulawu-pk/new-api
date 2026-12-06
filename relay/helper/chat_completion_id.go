package helper

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

var (
	kwChatCmplDash = []byte("chatcmpl-")
	kwRespUnder    = []byte("resp_")
	kwMsgUnder     = []byte("msg_")
)

// NormalizeChatCompletionID changes only the top-level ID of a chat completion.
// Splicing the string value preserves all other response bytes.
func NormalizeChatCompletionID(payload []byte) []byte {
	return normalizeChatCompletionImpl(payload, false, true)
}

func formatNormalizedChatID(payload []byte, valStart, valEnd int) (string, bool) {
	if valEnd-valStart < 2 || payload[valStart] != '"' {
		return "", false
	}
	inner := payload[valStart+1 : valEnd-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		if bytes.HasPrefix(inner, kwChatCmplDash) {
			return "", false
		}
		suffix := inner
		if bytes.HasPrefix(suffix, kwRespUnder) {
			suffix = suffix[len(kwRespUnder):]
		} else if bytes.HasPrefix(suffix, kwMsgUnder) {
			suffix = suffix[len(kwMsgUnder):]
		}
		if isSafeJSONASCII(suffix) {
			var buf [64]byte
			b := buf[:0]
			b = append(b, `"chatcmpl-`...)
			b = append(b, suffix...)
			b = append(b, '"')
			return string(b), true
		}
		normalized, err := common.Marshal("chatcmpl-" + string(suffix))
		if err != nil {
			return "", false
		}
		return string(normalized), true
	}

	raw := gjson.Parse(bytesToStringRO(payload[valStart:valEnd])).Str
	if strings.HasPrefix(raw, "chatcmpl-") {
		return "", false
	}
	suffix := raw
	for _, prefix := range []string{"chatcmpl-", "resp_", "msg_"} {
		if rest, ok := strings.CutPrefix(suffix, prefix); ok {
			suffix = rest
			break
		}
	}
	normalized, err := common.Marshal("chatcmpl-" + suffix)
	if err != nil {
		return "", false
	}
	return string(normalized), true
}

// isSafeJSONASCII reports whether b can be embedded verbatim inside a JSON
// string with the exact same output as encoding/json.Marshal.
func isSafeJSONASCII(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}
