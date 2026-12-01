package openai

import (
	"strconv"
	"strings"
	"unicode/utf8"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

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
	stops  []string
	hold   int // 每路要多留的字节数 = 最长停止词长度 - 1，防止停止词跨块
	bufs   map[int]*strings.Builder
	hit    bool
}

func newChatStopFilter(info *relaycommon.RelayInfo) *chatStopFilter {
	if info == nil || len(info.ClientStopSequences) == 0 || !isCompatibleChat(info) {
		return nil
	}
	stops := make([]string, 0, len(info.ClientStopSequences))
	stops = append(stops, info.ClientStopSequences...)
	f := &chatStopFilter{stops: stops, bufs: map[int]*strings.Builder{}}
	for _, s := range stops {
		if len(s) > f.hold {
			f.hold = len(s)
		}
	}
	f.hold--
	if f.hold < 0 {
		f.hold = 0
	}
	return f
}

// feed 把新到的一段正文喂进来，返回这次应该发给客户端的前缀；
// hit 为 true 表示这一块里命中了停止词（停止词及其后内容不再下发）。
func (f *chatStopFilter) feed(idx int, chunk string) (string, bool) {
	buf, ok := f.bufs[idx]
	if !ok {
		buf = &strings.Builder{}
		f.bufs[idx] = buf
	}
	buf.WriteString(chunk)
	pending := buf.String()
	cut := -1
	for _, s := range f.stops {
		if i := strings.Index(pending, s); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut >= 0 {
		emit := pending[:cut]
		buf.Reset()
		f.hit = true
		return emit, true
	}
	if len(pending) <= f.hold {
		// 整段压着等下一块，别清缓冲。
		return "", false
	}
	keep := len(pending) - f.hold
	// 不要把 UTF-8 字符切两半，退到最近的字符边界。
	for keep > 0 && !utf8.RuneStart(pending[keep]) {
		keep--
	}
	emit := pending[:keep]
	buf.Reset()
	buf.WriteString(pending[keep:])
	return emit, false
}

// FilterChunk 处理一个流式数据块；命中停止词之后的块只清正文，
// finish_reason 若是 length 改成 stop。
func (f *chatStopFilter) FilterChunk(data string) string {
	if f == nil || data == "" || !gjson.Valid(data) {
		return data
	}
	choices := gjson.Get(data, "choices")
	if !choices.IsArray() {
		return data
	}
	out := data
	changed := false
	choices.ForEach(func(key, choice gjson.Result) bool {
		pos := key.String()
		content := choice.Get("delta.content")
		hasContent := content.Exists() && content.Type == gjson.String
		if f.hit {
			if hasContent && content.String() != "" {
				out, _ = sjson.Delete(out, "choices."+pos+".delta.content")
				changed = true
			}
			if fr := choice.Get("finish_reason"); fr.Type == gjson.String && fr.String() == "length" {
				out, _ = sjson.Set(out, "choices."+pos+".finish_reason", "stop")
				changed = true
			}
			return true
		}
		if !hasContent {
			return true
		}
		emit, hit := f.feed(int(key.Int()), content.String())
		if emit != content.String() {
			out, _ = sjson.Set(out, "choices."+pos+".delta.content", emit)
			changed = true
		}
		if hit {
			if fr := choice.Get("finish_reason"); fr.Type == gjson.String && fr.String() == "length" {
				out, _ = sjson.Set(out, "choices."+pos+".finish_reason", "stop")
				changed = true
			}
		}
		return true
	})
	if !changed {
		return data
	}
	return out
}

// InjectTail 在流结束时把还压着的最后几个字补进末端数据块（通常是没有
// 正文的 finish 块）。没命中停止词时调用。
func (f *chatStopFilter) InjectTail(data string) string {
	if f == nil || f.hit || len(f.bufs) == 0 {
		return data
	}
	out := data
	created := false
	for idx, buf := range f.bufs {
		tail := buf.String()
		buf.Reset()
		if tail == "" {
			continue
		}
		pos := strconv.Itoa(idx)
		if !gjson.Valid(out) || !gjson.Get(out, "choices").IsArray() {
			if !created {
				out = `{"choices":[{"index":0,"delta":{}}]}`
				created = true
			}
			pos = "0"
		}
		out, _ = sjson.Set(out, "choices."+pos+".delta.content", tail)
		if idxRes := gjson.Get(out, "choices."+pos+".index"); !idxRes.Exists() {
			out, _ = sjson.Set(out, "choices."+pos+".index", idx)
		}
	}
	return out
}

// trimChatStopContent 在非流式正文里按停止词截断，返回新正文和是否命中。
func trimChatStopContent(content string, stops []string) (string, bool) {
	cut := -1
	for _, s := range stops {
		if i := strings.Index(content, s); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut < 0 {
		return content, false
	}
	return content[:cut], true
}

// trimChatCompletionsBody 非流式 chat 回包的截断入口。
func trimChatCompletionsBody(body []byte, stops []string) []byte {
	if len(stops) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	choices := gjson.GetBytes(body, "choices")
	if !choices.IsArray() {
		return body
	}
	out := body
	changed := false
	choices.ForEach(func(key, choice gjson.Result) bool {
		content := choice.Get("message.content")
		if !content.Exists() || content.Type != gjson.String {
			return true
		}
		trimmed, hit := trimChatStopContent(content.String(), stops)
		if !hit {
			return true
		}
		pos := key.String()
		var err error
		out, err = sjson.SetBytes(out, "choices."+pos+".message.content", trimmed)
		if err != nil {
			return true
		}
		if fr := choice.Get("finish_reason"); fr.Type == gjson.String && fr.String() != "stop" {
			out, _ = sjson.SetBytes(out, "choices."+pos+".finish_reason", "stop")
		}
		changed = true
		return true
	})
	if !changed {
		return body
	}
	return out
}
