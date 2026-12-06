package helper

import (
	"bytes"

	"github.com/tidwall/gjson"
)

// NormalizeChatCompletion applies client-visible defaults after channel-specific formatting.
func NormalizeChatCompletion(payload []byte) []byte {
	return normalizeChatCompletionImpl(payload, true, true)
}

// EnsureChatCachedTokens fills a missing cache count without re-encoding usage.
func EnsureChatCachedTokens(payload []byte) []byte {
	if !bytes.Contains(payload, kwUsage) && !bytes.Contains(payload, kwEscU) {
		return payload
	}
	return normalizeChatCompletionImpl(payload, true, false)
}

type chatEdit struct {
	from int
	to   int
	text string
	isID bool
}

func normalizeChatCompletionImpl(payload []byte, doCachedTokens, doID bool) []byte {
	start := skipJSONWS(payload, 0)
	if start >= len(payload) || payload[start] != '{' {
		return payload
	}

	var editBuf [4]chatEdit
	edits := editBuf[:0]
	sawObject := false
	isChatObject := false

	const count = `"cached_tokens":0`
	const details = `{` + count + `}`

	p := skipJSONWS(payload, start+1)
	if p >= len(payload) {
		return payload
	}
	if payload[p] != '}' {
		for {
			if payload[p] != '"' {
				return payload
			}
			kStart := p
			kEnd, kEsc := scanJSONStringEnd(payload, p)
			if kEnd < 0 {
				return payload
			}
			p = skipJSONWS(payload, kEnd)
			if p >= len(payload) || payload[p] != ':' {
				return payload
			}
			vStart := skipJSONWS(payload, p+1)
			if vStart >= len(payload) {
				return payload
			}
			vEnd := skipJSONValue(payload, vStart)
			if vEnd < 0 {
				return payload
			}

			if !sawObject && jsonKeyEquals(payload, kStart, kEnd, kEsc, "object") {
				sawObject = true
				if payload[vStart] == '"' {
					hasEsc := bytes.IndexByte(payload[vStart+1:vEnd-1], '\\') >= 0
					objVal := jsonStringValue(payload, vStart, vEnd, hasEsc)
					isChatObject = objVal == "chat.completion" || objVal == "chat.completion.chunk"
				}
			} else if doID && payload[vStart] == '"' && jsonKeyEquals(payload, kStart, kEnd, kEsc, "id") {
				inner := payload[vStart+1 : vEnd-1]
				if bytes.IndexByte(inner, '\\') >= 0 || !bytes.HasPrefix(inner, kwChatCmplDash) {
					edits = append(edits, chatEdit{from: vStart, to: vEnd, isID: true})
				}
			} else if doCachedTokens && payload[vStart] == '{' && jsonKeyEquals(payload, kStart, kEnd, kEsc, "usage") {
				edits = collectUsageCachedTokenEdits(payload, vStart, vEnd, edits, count, details)
			}

			p = skipJSONWS(payload, vEnd)
			if p >= len(payload) {
				return payload
			}
			if payload[p] == ',' {
				p = skipJSONWS(payload, p+1)
				if p >= len(payload) {
					return payload
				}
				continue
			}
			if payload[p] == '}' {
				p++
				break
			}
			return payload
		}
	} else {
		p++
	}

	if !isChatObject || len(edits) == 0 || skipJSONWS(payload, p) != len(payload) {
		return payload
	}

	// Resolve any deferred ID edits (e.g. escaped "chatcmpl\u002d..." may turn out clean).
	var spliceBuf [4]byteSplice
	splices := spliceBuf[:0]
	for _, e := range edits {
		if e.isID {
			if replacement, changed := formatNormalizedChatID(payload, e.from, e.to); changed {
				splices = append(splices, byteSplice{from: e.from, to: e.to, text: replacement})
			}
		} else {
			splices = append(splices, byteSplice{from: e.from, to: e.to, text: e.text})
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

func collectUsageCachedTokenEdits(payload []byte, usageStart, usageEnd int, edits []chatEdit, count, details string) []chatEdit {
	found := false
	p := skipJSONWS(payload, usageStart+1)
	if p >= len(payload) {
		return edits
	}
	if payload[p] != '}' {
		for {
			if payload[p] != '"' {
				return edits
			}
			kStart := p
			kEnd, kEsc := scanJSONStringEnd(payload, p)
			if kEnd < 0 {
				return edits
			}
			p = skipJSONWS(payload, kEnd)
			if p >= len(payload) || payload[p] != ':' {
				return edits
			}
			vStart := skipJSONWS(payload, p+1)
			if vStart >= len(payload) {
				return edits
			}
			vEnd := skipJSONValue(payload, vStart)
			if vEnd < 0 {
				return edits
			}
			if jsonKeyEquals(payload, kStart, kEnd, kEsc, "prompt_tokens_details") {
				found = true
				switch {
				case isJSONNull(payload, vStart, vEnd):
					edits = append(edits, chatEdit{from: vStart, to: vEnd, text: details})
				case payload[vStart] == '{':
					if !jsonObjectHasKey(payload, vStart, "cached_tokens") {
						member := count
						if skipJSONWS(payload, vStart+1) < vEnd-1 {
							member = count + ","
						}
						edits = append(edits, chatEdit{from: vStart + 1, to: vStart + 1, text: member})
					}
				}
			}
			p = skipJSONWS(payload, vEnd)
			if p >= len(payload) {
				return edits
			}
			if payload[p] == ',' {
				p = skipJSONWS(payload, p+1)
				if p >= len(payload) {
					return edits
				}
				continue
			}
			if payload[p] == '}' {
				break
			}
			return edits
		}
	}
	if !found {
		member := `"prompt_tokens_details":` + details
		if skipJSONWS(payload, usageStart+1) < usageEnd-1 {
			member += ","
		}
		edits = append(edits, chatEdit{from: usageStart + 1, to: usageStart + 1, text: member})
	}
	return edits
}

func jsonObjectHasKey(payload []byte, objStart int, target string) bool {
	p := skipJSONWS(payload, objStart+1)
	if p >= len(payload) || payload[p] == '}' {
		return false
	}
	for {
		if payload[p] != '"' {
			return false
		}
		kStart := p
		kEnd, kEsc := scanJSONStringEnd(payload, p)
		if kEnd < 0 {
			return false
		}
		if jsonKeyEquals(payload, kStart, kEnd, kEsc, target) {
			return true
		}
		p = skipJSONWS(payload, kEnd)
		if p >= len(payload) || payload[p] != ':' {
			return false
		}
		vStart := skipJSONWS(payload, p+1)
		if vStart >= len(payload) {
			return false
		}
		vEnd := skipJSONValue(payload, vStart)
		if vEnd < 0 {
			return false
		}
		p = skipJSONWS(payload, vEnd)
		if p >= len(payload) || payload[p] != ',' {
			return false
		}
		p = skipJSONWS(payload, p+1)
		if p >= len(payload) {
			return false
		}
	}
}
