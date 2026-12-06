package openai

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// chatStopFilter 按客户端给的停止词在本地截断 chat 回包。
//
// 为什么需要它：上游 GPT 后端（responses 系）把请求里的 stop 收下就丢，
// 回包里照样出现停止词。核对过直连上游的 chat 原始请求，非流式和流式都
// 不拦。这里在回包出口按 OpenAI 语义补齐：正文截到第一个停止词之前，
// 停止词本身不返回，finish_reason 记 stop。
type chatStopFilter struct {
	stops     []string
	stopsB    [][]byte
	firstMask [4]uint64
	hold      int // 每路要多留的字节数 = 最长停止词长度 - 1，防止停止词跨块
	buf0      []byte
	bufs      map[int][]byte
	hits      map[int]bool
}

func newChatStopFilter(info *relaycommon.RelayInfo) *chatStopFilter {
	if info == nil || len(info.ClientStopSequences) == 0 || !isCompatibleChat(info) {
		return nil
	}
	stops := make([]string, len(info.ClientStopSequences))
	stopsB := make([][]byte, len(info.ClientStopSequences))
	var mask [4]uint64
	hold := 0
	for i, s := range info.ClientStopSequences {
		stops[i] = s
		stopsB[i] = []byte(s)
		if len(s) > 0 {
			c := s[0]
			mask[c>>6] |= 1 << (c & 63)
		}
		if len(s) > hold {
			hold = len(s)
		}
	}
	hold--
	if hold < 0 {
		hold = 0
	}
	return &chatStopFilter{
		stops:     stops,
		stopsB:    stopsB,
		firstMask: mask,
		hold:      hold,
	}
}

func findEarliestStopBytes(b []byte, stops [][]byte, firstMask [4]uint64) int {
	n := len(stops)
	if n == 0 || len(b) == 0 {
		return -1
	}
	if n == 1 {
		return bytes.Index(b, stops[0])
	}
	if len(b) <= 96 {
		for i := 0; i < len(b); i++ {
			c := b[i]
			if (firstMask[c>>6] & (1 << (c & 63))) == 0 {
				continue
			}
			rem := b[i:]
			for _, s := range stops {
				if len(s) > 0 && s[0] == c && len(rem) >= len(s) && bytes.Equal(rem[:len(s)], s) {
					return i
				}
			}
		}
		return -1
	}
	cut := -1
	for _, s := range stops {
		if len(s) == 0 {
			return 0
		}
		search := b
		if cut >= 0 {
			limit := cut + len(s) - 1
			if limit < len(search) {
				search = search[:limit]
			}
		}
		if i := bytes.Index(search, s); i >= 0 && (cut < 0 || i < cut) {
			cut = i
			if cut == 0 {
				return 0
			}
		}
	}
	return cut
}

func (f *chatStopFilter) getBuf(idx int) []byte {
	if idx == 0 {
		return f.buf0
	}
	return f.bufs[idx]
}

func (f *chatStopFilter) setBuf(idx int, b []byte) {
	if idx == 0 {
		f.buf0 = b
		return
	}
	if f.bufs == nil {
		f.bufs = make(map[int][]byte, 2)
	}
	f.bufs[idx] = b
}

// feedSplit appends chunk to idx's pending buffer and computes (emit, remain, hit)
// backed by the returned pending slice. The caller must consume emit before
// calling finishBuf with remain.
func (f *chatStopFilter) feedSplit(idx int, chunk []byte) (pending, emit, remain []byte, hit bool) {
	buf := append(f.getBuf(idx), chunk...)
	cut := findEarliestStopBytes(buf, f.stopsB, f.firstMask)
	if cut >= 0 {
		if f.hits == nil {
			f.hits = make(map[int]bool)
		}
		f.hits[idx] = true
		return buf, buf[:cut], nil, true
	}
	if len(buf) <= f.hold {
		return buf, nil, buf, false
	}
	if f.hold == 0 {
		return buf, buf, nil, false
	}
	keep := len(buf) - f.hold
	for keep > 0 && !utf8.RuneStart(buf[keep]) {
		keep--
	}
	return buf, buf[:keep], buf[keep:], false
}

func (f *chatStopFilter) commitBuf(idx int, pending, remain []byte) {
	if len(remain) == 0 {
		f.setBuf(idx, pending[:0])
		return
	}
	n := copy(pending[:cap(pending)], remain)
	f.setBuf(idx, pending[:n])
}

type byteEdit struct {
	from int
	to   int
	repl []byte
}

func applyByteEdits(src []byte, edits []byteEdit) []byte {
	// Insertion sort by from offset (typically 1-2 edits).
	for i := 1; i < len(edits); i++ {
		cur := edits[i]
		j := i - 1
		for j >= 0 && edits[j].from > cur.from {
			edits[j+1] = edits[j]
			j--
		}
		edits[j+1] = cur
	}
	delta := 0
	for _, e := range edits {
		delta += len(e.repl) - (e.to - e.from)
	}
	out := make([]byte, 0, len(src)+delta)
	pos := 0
	for _, e := range edits {
		out = append(out, src[pos:e.from]...)
		out = append(out, e.repl...)
		pos = e.to
	}
	out = append(out, src[pos:]...)
	return out
}

func findFirstChoicesArray(b []byte) (int, bool) {
	rootStart := helper.SkipJSONWS(b, 0)
	if rootStart >= len(b) || b[rootStart] != '{' {
		return -1, false
	}
	arrStart := -1
	_, _ = helper.JSONObjectEach(b, rootStart, func(kStart, kEnd int, kEsc bool, vStart, _ int) bool {
		if helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "choices") {
			if b[vStart] == '[' {
				arrStart = vStart
			}
			return false
		}
		return true
	})
	return arrStart, arrStart >= 0
}

func deleteFirstKeyFromObject(b []byte, objStart int, target string) []byte {
	out := make([]byte, 0, 64)
	out = append(out, '{')
	begin := len(out)
	deleted := false
	_, _ = helper.JSONObjectEach(b, objStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
		if !deleted && helper.JSONKeyEquals(b, kStart, kEnd, kEsc, target) {
			deleted = true
			return true
		}
		if len(out) > begin {
			out = append(out, ',')
		}
		out = append(out, b[kStart:kEnd]...)
		out = append(out, ':')
		out = append(out, b[vStart:vEnd]...)
		return true
	})
	out = append(out, '}')
	return out
}

var jsonStopLiteral = []byte(`"stop"`)

// FilterChunk 处理一个流式数据块；命中停止词之后的块只清正文，
// finish_reason 若是 length 改成 stop。
func (f *chatStopFilter) FilterChunk(data string) string {
	if f == nil || data == "" {
		return data
	}
	b := helper.StringToBytesRO(data)
	if !helper.ValidJSONBytes(b) {
		return data
	}
	arrStart, ok := findFirstChoicesArray(b)
	if !ok {
		return data
	}

	// Fast path for the common single-choice chunk without hit.
	var editsBuf [4]byteEdit
	edits := editsBuf[:0]
	var singleOut []byte
	choiceCount := 0

	_, _ = helper.JSONArrayEach(b, arrStart, func(idx int, cStart, _ int) bool {
		choiceCount++
		if b[cStart] != '{' {
			return true
		}
		deltaStart, deltaEnd := -1, -1
		contentStart, contentEnd := -1, -1
		contentEsc := false
		frStart, frEnd := -1, -1
		frEsc := false
		indexSeen := false

		_, _ = helper.JSONObjectEach(b, cStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
			if !indexSeen && helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "index") {
				indexSeen = true
				idx = int(gjson.ParseBytes(b[vStart:vEnd]).Int())
				return true
			}
			if deltaStart < 0 && helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "delta") {
				deltaStart, deltaEnd = vStart, vEnd
				if b[vStart] == '{' {
					_, _ = helper.JSONObjectEach(b, vStart, func(dkStart, dkEnd int, dkEsc bool, dvStart, dvEnd int) bool {
						if helper.JSONKeyEquals(b, dkStart, dkEnd, dkEsc, "content") {
							if b[dvStart] == '"' {
								contentStart, contentEnd = dvStart, dvEnd
								contentEsc = bytes.IndexByte(b[dvStart+1:dvEnd-1], '\\') >= 0
							}
							return false
						}
						return true
					})
				}
				return true
			}
			if frStart < 0 && helper.JSONKeyEquals(b, kStart, kEnd, kEsc, "finish_reason") {
				if b[vStart] == '"' {
					frStart, frEnd = vStart, vEnd
					frEsc = bytes.IndexByte(b[vStart+1:vEnd-1], '\\') >= 0
				}
			}
			return true
		})

		hasContent := contentStart >= 0
		var contentBytes []byte
		if hasContent {
			if !contentEsc {
				contentBytes = b[contentStart+1 : contentEnd-1]
			} else {
				contentBytes = []byte(helper.JSONStringValue(b, contentStart, contentEnd, true))
			}
		}

		isLengthFR := frStart >= 0 && helper.JSONStringValue(b, frStart, frEnd, frEsc) == "length"

		if f.hits[idx] {
			if hasContent && len(contentBytes) > 0 {
				edits = append(edits, byteEdit{
					from: deltaStart,
					to:   deltaEnd,
					repl: deleteFirstKeyFromObject(b, deltaStart, "content"),
				})
			}
			if isLengthFR {
				edits = append(edits, byteEdit{from: frStart, to: frEnd, repl: jsonStopLiteral})
			}
			return true
		}

		if !hasContent {
			return true
		}

		pending, emit, remain, hit := f.feedSplit(idx, contentBytes)
		if !bytes.Equal(emit, contentBytes) {
			if choiceCount == 1 && len(edits) == 0 && !(hit && isLengthFR) && singleOut == nil {
				// Direct single-allocation splice for the overwhelming 1-choice stream case.
				singleOut = make([]byte, 0, len(b)+(len(emit)-len(contentBytes))+8)
				singleOut = append(singleOut, b[:contentStart]...)
				singleOut = helper.AppendJSONStringBytes(singleOut, emit)
				singleOut = append(singleOut, b[contentEnd:]...)
			} else {
				if singleOut != nil {
					// Fallback if a second choice unexpectedly appears: we already lost the
					// first choice's span only if we didn't save it; cannot happen for 1-choice,
					// handle gracefully by re-applying edits to singleOut below? Instead, only
					// materialize singleOut after verifying single choice or save repl.
				}
				repl := helper.AppendJSONStringBytes(make([]byte, 0, len(emit)+2), emit)
				edits = append(edits, byteEdit{from: contentStart, to: contentEnd, repl: repl})
			}
		}
		f.commitBuf(idx, pending, remain)

		if hit && isLengthFR {
			edits = append(edits, byteEdit{from: frStart, to: frEnd, repl: jsonStopLiteral})
		}
		return true
	})

	if singleOut != nil {
		if len(edits) == 0 && choiceCount == 1 {
			return unsafe.String(unsafe.SliceData(singleOut), len(singleOut))
		}
		// Rare multi-choice chunk where choice 0 took the fast path and a later choice also edited:
		// re-run edits against the original byte offsets safely? Wait: singleOut was built from b
		// and offsets for choice >= 1 shifted by len(singleOut)-len(b). Adjust offsets cleanly.
		shift := len(singleOut) - len(b)
		for i := range edits {
			edits[i].from += shift
			edits[i].to += shift
		}
		out := applyByteEdits(singleOut, edits)
		return unsafe.String(unsafe.SliceData(out), len(out))
	}

	if len(edits) == 0 {
		return data
	}
	out := applyByteEdits(b, edits)
	return unsafe.String(unsafe.SliceData(out), len(out))
}

// InjectTail 在流结束时把还压着的最后几个字补进末端数据块（通常是没有
// 正文的 finish 块）。没命中停止词时调用。
func (f *chatStopFilter) InjectTail(data string) string {
	if f == nil || (len(f.buf0) == 0 && len(f.bufs) == 0) || !gjson.Valid(data) {
		return data
	}
	choices := gjson.Get(data, "choices")
	if !choices.IsArray() {
		return data
	}
	out := data
	count := 0
	inject := func(pos, idx int, choice gjson.Result) {
		buf := f.getBuf(idx)
		if len(buf) == 0 || f.hits[idx] {
			return
		}
		path := "choices." + strconv.Itoa(pos)
		out, _ = sjson.Set(out, path+".delta.content", choice.Get("delta.content").String()+string(buf))
		if !choice.Get("index").Exists() {
			out, _ = sjson.Set(out, path+".index", idx)
		}
		f.setBuf(idx, buf[:0])
	}
	choices.ForEach(func(key, choice gjson.Result) bool {
		pos := int(key.Int())
		idx := pos
		if index := choice.Get("index"); index.Exists() {
			idx = int(index.Int())
		}
		inject(pos, idx, choice)
		count++
		return true
	})
	// Usage-only or sparse final frame: append missing choices, never use
	// a logical choice index as an array offset.
	if len(f.buf0) > 0 {
		inject(count, 0, gjson.Result{})
		count++
	}
	for idx, buf := range f.bufs {
		if len(buf) > 0 && !f.hits[idx] {
			inject(count, idx, gjson.Result{})
			count++
		}
	}
	return out
}

// trimChatStopContent 在非流式正文里按停止词截断，返回新正文和是否命中。
func trimChatStopContent(content string, stops []string) (string, bool) {
	cut := -1
	for _, s := range stops {
		search := content
		if cut >= 0 {
			limit := cut + len(s) - 1
			if limit < len(search) {
				search = search[:limit]
			}
		}
		if i := strings.Index(search, s); i >= 0 && (cut < 0 || i < cut) {
			cut = i
			if cut == 0 {
				break
			}
		}
	}
	if cut < 0 {
		return content, false
	}
	return content[:cut], true
}

// trimChatCompletionsBody 非流式 chat 回包的截断入口。
func trimChatCompletionsBody(body []byte, stops []string) []byte {
	if len(stops) == 0 || !helper.ValidJSONBytes(body) {
		return body
	}
	arrStart, ok := findFirstChoicesArray(body)
	if !ok {
		return body
	}

	var stopsBuf [8][]byte
	stopsB := stopsBuf[:0]
	var firstMask [4]uint64
	for _, s := range stops {
		stopsB = append(stopsB, helper.StringToBytesRO(s))
		if len(s) > 0 {
			c := s[0]
			firstMask[c>>6] |= 1 << (c & 63)
		}
	}

	var editsBuf [4]byteEdit
	edits := editsBuf[:0]

	_, _ = helper.JSONArrayEach(body, arrStart, func(_ int, cStart, _ int) bool {
		if body[cStart] != '{' {
			return true
		}
		contentStart, contentEnd := -1, -1
		contentEsc := false
		frStart, frEnd := -1, -1
		frEsc := false

		_, _ = helper.JSONObjectEach(body, cStart, func(kStart, kEnd int, kEsc bool, vStart, vEnd int) bool {
			if contentStart < 0 && helper.JSONKeyEquals(body, kStart, kEnd, kEsc, "message") {
				if body[vStart] == '{' {
					_, _ = helper.JSONObjectEach(body, vStart, func(mkStart, mkEnd int, mkEsc bool, mvStart, mvEnd int) bool {
						if helper.JSONKeyEquals(body, mkStart, mkEnd, mkEsc, "content") {
							if body[mvStart] == '"' {
								contentStart, contentEnd = mvStart, mvEnd
								contentEsc = bytes.IndexByte(body[mvStart+1:mvEnd-1], '\\') >= 0
							}
							return false
						}
						return true
					})
				}
				return true
			}
			if frStart < 0 && helper.JSONKeyEquals(body, kStart, kEnd, kEsc, "finish_reason") {
				if body[vStart] == '"' {
					frStart, frEnd = vStart, vEnd
					frEsc = bytes.IndexByte(body[vStart+1:vEnd-1], '\\') >= 0
				}
			}
			return true
		})

		if contentStart < 0 {
			return true
		}

		if !contentEsc {
			raw := body[contentStart+1 : contentEnd-1]
			cut := findEarliestStopBytes(raw, stopsB, firstMask)
			if cut < 0 {
				return true
			}
			// Zero-escape fast splice: simply delete the truncated suffix inside the quotes.
			edits = append(edits, byteEdit{from: contentStart + 1 + cut, to: contentEnd - 1})
		} else {
			content := helper.JSONStringValue(body, contentStart, contentEnd, true)
			trimmed, hit := trimChatStopContent(content, stops)
			if !hit {
				return true
			}
			repl := helper.AppendJSONString(make([]byte, 0, len(trimmed)+2), trimmed)
			edits = append(edits, byteEdit{from: contentStart, to: contentEnd, repl: repl})
		}

		if frStart >= 0 && helper.JSONStringValue(body, frStart, frEnd, frEsc) != "stop" {
			edits = append(edits, byteEdit{from: frStart, to: frEnd, repl: jsonStopLiteral})
		}
		return true
	})

	if len(edits) == 0 {
		return body
	}
	return applyByteEdits(body, edits)
}
