package openai

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stopTestInfo(stops []string) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{
		RelayMode:           relayconstant.RelayModeChatCompletions,
		ClientStopSequences: stops,
	}
	info.ChannelMeta = &relaycommon.ChannelMeta{}
	info.ChannelType = constant.ChannelTypeOpenAI
	return info
}

func TestParseStopSequences(t *testing.T) {
	assert.Nil(t, relaycommon.ParseStopSequences(nil))
	assert.Equal(t, []string{"END"}, relaycommon.ParseStopSequences("END"))
	assert.Equal(t, []string{"END", "STOP"}, relaycommon.ParseStopSequences([]any{"END", "STOP"}))
	assert.Equal(t, []string{"END"}, relaycommon.ParseStopSequences([]string{"END"}))
	assert.Nil(t, relaycommon.ParseStopSequences(""))
	assert.Nil(t, relaycommon.ParseStopSequences([]any{"", 3}))
}

func TestTrimChatCompletionsBody(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-1","model":"gpt-6.2-astra","choices":[{"index":0,"message":{"role":"assistant","content":"AAA\nEND\nBBB"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":9,"total_tokens":19}}`)
	out := trimChatCompletionsBody(body, []string{"END"})
	var got struct {
		Choices []struct {
			Message      struct{ Content string } `json:"message"`
			FinishReason string                   `json:"finish_reason"`
		} `json:"choices"`
		Usage map[string]any `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	assert.Equal(t, "AAA\n", got.Choices[0].Message.Content)
	assert.Equal(t, "stop", got.Choices[0].FinishReason)
	assert.Equal(t, float64(9), got.Usage["completion_tokens"], "usage 保持上游原值")

	// 没命中：字节完全不动
	assert.Equal(t, string(body), string(trimChatCompletionsBody(body, []string{"ZZZ"})))

	// 命中在开头
	start := []byte(`{"choices":[{"index":0,"message":{"content":"END rest"},"finish_reason":"length"}]}`)
	out = trimChatCompletionsBody(start, []string{"END"})
	assert.Contains(t, string(out), `"content":""`)
	assert.Contains(t, string(out), `"finish_reason":"stop"`)

	// 多停止词取最早的
	multi := []byte(`{"choices":[{"index":0,"message":{"content":"x STOP y END z"},"finish_reason":"stop"}]}`)
	out = trimChatCompletionsBody(multi, []string{"END", "STOP"})
	assert.Contains(t, string(out), `"content":"x "`)

	// tool_calls 没有正文：不动
	tool := []byte(`{"choices":[{"index":0,"message":{"content":null,"tool_calls":[{"id":"c1"}]},"finish_reason":"tool_calls"}]}`)
	assert.Equal(t, string(tool), string(trimChatCompletionsBody(tool, []string{"END"})))

	// 非法 JSON：原样返回
	assert.Equal(t, "not json", string(trimChatCompletionsBody([]byte("not json"), []string{"END"})))
}

func TestChatStopFilterStreamSplit(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))
	require.NotNil(t, f)

	chunks := []string{"AA", "A\nE", "ND\nBBB", "more"}
	var got string
	for i, c := range chunks {
		data := `{"choices":[{"index":0,"delta":{"content":` + mustJSON(c) + `}}]}`
		out := f.FilterChunk(data)
		var parsed struct {
			Choices []struct {
				Delta        struct{ Content string } `json:"delta"`
				FinishReason *string                  `json:"finish_reason"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &parsed))
		got += parsed.Choices[0].Delta.Content
		if i == 1 {
			assert.False(t, f.hits[0], "停止词还没到齐")
		}
		if i == 2 {
			assert.True(t, f.hits[0], "这一块应该命中")
		}
	}
	assert.Equal(t, "AAA\n", got)

	final := `{"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`
	out := f.FilterChunk(final)
	assert.Contains(t, out, `"finish_reason":"stop"`)
}

func TestChatStopFilterNoHitFlushTail(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))
	require.NotNil(t, f)

	got := ""
	got += mustContent(t, f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"hello wor"}}]}`))
	got += mustContent(t, f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"ld"}}]}`))
	assert.Equal(t, "hello wor", got, "最后 hold(2) 个字节压着等停止词边界")

	final := f.InjectTail(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
	got += mustContent(t, final)
	assert.Equal(t, "hello world", got)

	// 命中之后 InjectTail 不再补
	f2 := newChatStopFilter(stopTestInfo([]string{"END"}))
	f2.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"abc EN"}}]}`)
	f2.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"D tail"}}]}`)
	assert.True(t, f2.hits[0])
	assert.Equal(t, `{"choices":[{"index":0,"delta":{"content":"ZZZ"}}]}`, f2.InjectTail(`{"choices":[{"index":0,"delta":{"content":"ZZZ"}}]}`))
}

func TestChatStopFilterInjectTailIntoUsageOnlyFrame(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))
	f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":"ab"}}]}`)
	final := f.InjectTail(`{"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":3}}`)
	var parsed struct {
		ID      string `json:"id"`
		Choices []struct {
			Index int                      `json:"index"`
			Delta struct{ Content string } `json:"delta"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal([]byte(final), &parsed))
	require.Len(t, parsed.Choices, 1)
	assert.Equal(t, "chatcmpl-1", parsed.ID)
	assert.Equal(t, 0, parsed.Choices[0].Index)
	assert.Equal(t, "ab", parsed.Choices[0].Delta.Content)
}

func TestChatStopFilterUTF8Safe(t *testing.T) {
	f := newChatStopFilter(stopTestInfo([]string{"END"}))
	var got string
	for _, c := range []string{"你好世", "界 END 后面"} {
		got += mustContent(t, f.FilterChunk(`{"choices":[{"index":0,"delta":{"content":`+mustJSON(c)+`}}]}`))
	}
	assert.Equal(t, "你好世界 ", got)
	for _, r := range got {
		require.NotEqual(t, rune(0xFFFD), r, "不能出现半个汉字")
	}
}

func TestChatStopFilterInactiveOutsideChat(t *testing.T) {
	info := stopTestInfo([]string{"END"})
	info.RelayMode = relayconstant.RelayModeResponses
	assert.Nil(t, newChatStopFilter(info))
	assert.Nil(t, newChatStopFilter(stopTestInfo(nil)))
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func mustContent(t *testing.T, data string) string {
	t.Helper()
	var parsed struct {
		Choices []struct {
			Delta struct{ Content string } `json:"delta"`
		} `json:"choices"`
	}
	require.NoError(t, json.Unmarshal([]byte(data), &parsed))
	require.Len(t, parsed.Choices, 1)
	return parsed.Choices[0].Delta.Content
}
