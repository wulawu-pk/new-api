package helper

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

var (
	kwChatCmplUnder = []byte("chatcmpl_")
	kwMsgDash       = []byte("msg-")
)

// NormalizeClaudeMessageID rewrites only the ID string tokens of a Claude
// message or message_start, leaving the original payload untouched.
func NormalizeClaudeMessageID(payload []byte) []byte {
	payload, ambiguous := canonicalClaudeType(payload)
	if ambiguous {
		return sanitizeAmbiguousClaudeEnvelope(payload)
	}
	return normalizeClaudeIDs(payload, false)
}

// Canonicalize only ambiguous envelopes. Keep the first discriminator and
// let callers sanitize both possible message locations in that case.
func canonicalClaudeType(payload []byte) ([]byte, bool) {
	if bytes.Count(payload, []byte(`"type"`)) < 2 && !bytes.Contains(payload, kwEscU) {
		return payload, false
	}
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' || countUsageKeyBytes(payload, start, "type") < 2 || !gjson.ValidBytes(payload) {
		return payload, false
	}
	out := make([]byte, 1, len(payload))
	out[0] = '{'
	seen := false
	_, _ = jsonObjectEach(payload, start, func(ks, ke int, esc bool, _, ve int) bool {
		if jsonKeyEquals(payload, ks, ke, esc, "type") {
			if seen {
				return true
			}
			seen = true
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(out, payload[ks:ve]...)
		return true
	})
	return append(out, '}'), true
}

func normalizeClaudeIDs(payload []byte, ambiguous bool) []byte {
	if !ambiguous && !bytes.Contains(payload, kwMessage) && !bytes.Contains(payload, kwEscU) {
		return payload
	}
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return payload
	}

	type idSpan struct{ from, to int }
	var rootBuf, msgBuf [4]idSpan
	rootIDs := rootBuf[:0]
	msgIDs := msgBuf[:0]

	sawType := false
	var kind uint8 // 1 = message, 2 = message_start

	objEnd, ok := jsonObjectEach(payload, start, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if !sawType && jsonKeyEquals(payload, kStart, kEnd, kEsc, "type") {
			sawType = true
			if payload[vStart] == '"' {
				hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
				t := jsonStringValue(payload, vStart, vEnd, hasEsc)
				switch t {
				case "message":
					kind = 1
				case "message_start":
					kind = 2
				}
			}
			return true
		}
		if payload[vStart] == '"' && jsonKeyEquals(payload, kStart, kEnd, kEsc, "id") {
			if (ambiguous || !sawType || kind == 1) && claudeIDMayNeedRewrite(payload, vStart, vEnd) {
				rootIDs = append(rootIDs, idSpan{from: vStart, to: vEnd})
			}
			return true
		}
		if payload[vStart] == '{' && (ambiguous || !sawType || kind == 2) && jsonKeyEquals(payload, kStart, kEnd, kEsc, "message") {
			_, _ = jsonObjectEach(payload, vStart, func(mkStart, mkEnd int, mkEsc bool, mvStart, mvEnd int) bool {
				if payload[mvStart] == '"' && jsonKeyEquals(payload, mkStart, mkEnd, mkEsc, "id") {
					if claudeIDMayNeedRewrite(payload, mvStart, mvEnd) {
						if ambiguous {
							rootIDs = append(rootIDs, idSpan{from: mvStart, to: mvEnd})
						} else {
							msgIDs = append(msgIDs, idSpan{from: mvStart, to: mvEnd})
						}
					}
				}
				return true
			})
		}
		return true
	})

	if !ok || objEnd < 0 || (!ambiguous && kind == 0) || skipJSONWS(payload, objEnd) != len(payload) {
		return payload
	}
	spans := rootIDs
	if !ambiguous && kind == 2 {
		spans = msgIDs
	}
	if len(spans) == 0 {
		return payload
	}

	var spliceBuf [4]byteSplice
	splices := spliceBuf[:0]
	for _, sp := range spans {
		if replacement, changed := formatNormalizedClaudeID(payload, sp.from, sp.to); changed {
			splices = append(splices, byteSplice{from: sp.from, to: sp.to, text: replacement})
		}
	}
	if len(splices) == 0 {
		return payload
	}
	if !gjson.ValidBytes(payload) {
		return payload
	}
	return applySplices(payload, splices)
}

func claudeIDMayNeedRewrite(payload []byte, valStart, valEnd int) bool {
	if valEnd-valStart <= 2 {
		return false // empty string "" is untouched
	}
	inner := payload[valStart+1 : valEnd-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		return true
	}
	return !bytes.HasPrefix(inner, kwMsgUnder)
}

func formatNormalizedClaudeID(payload []byte, valStart, valEnd int) (string, bool) {
	if valEnd-valStart <= 2 {
		return "", false
	}
	inner := payload[valStart+1 : valEnd-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		if bytes.HasPrefix(inner, kwMsgUnder) {
			return "", false
		}
		suffix := inner
		for _, prefix := range [][]byte{kwRespUnder, kwChatCmplDash, kwChatCmplUnder, kwMsgDash} {
			if bytes.HasPrefix(suffix, prefix) {
				if rest := suffix[len(prefix):]; len(rest) > 0 {
					suffix = rest
				}
				break
			}
		}
		if isSafeJSONASCII(suffix) {
			var buf [64]byte
			b := buf[:0]
			b = append(b, `"msg_`...)
			b = append(b, suffix...)
			b = append(b, '"')
			return string(b), true
		}
		normalized, err := common.Marshal("msg_" + string(suffix))
		if err != nil {
			return "", false
		}
		return string(normalized), true
	}

	raw := gjson.Parse(bytesToStringRO(payload[valStart:valEnd])).Str
	if raw == "" || strings.HasPrefix(raw, "msg_") {
		return "", false
	}
	suffix := raw
	for _, prefix := range []string{"resp_", "chatcmpl-", "chatcmpl_", "msg-"} {
		if rest, ok := strings.CutPrefix(suffix, prefix); ok {
			if rest != "" {
				suffix = rest
			}
			break
		}
	}
	normalized, err := common.Marshal("msg_" + suffix)
	if err != nil {
		return "", false
	}
	return string(normalized), true
}
