package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const nativeField = "native_finish_reason"

func requireNativeFinishAudit(t *testing.T, w *httptest.ResponseRecorder, c *gin.Context, info *relaycommon.RelayInfo) {
	t.Helper()
	other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1)
	require.Contains(t, gjson.Get(other.JSONString(), "admin_info.chat_sanitize.dropped_fields").Raw, `"native_finish_reason"`)
	require.NotContains(t, other.CloneWithoutAdminKey("chat_sanitize").JSONString(), nativeField)
	headers, err := common.Marshal(w.Header())
	require.NoError(t, err)
	require.NotContains(t, string(headers), nativeField)
	require.NotContains(t, w.Body.String(), nativeField)
}

func TestNativeFinishHandler(t *testing.T) {
	const grok = `{"id":"52300937-...","model":"grok-4.7-build","object":"chat.completion","service_tier":"default","system_fingerprint":"fp",` +
		`"choices":[{"finish_reason":"stop","index":0,"native_finish_reason":"stop","logprobs":null,"message":{"content":"ok","reasoning_content":null,"role":"assistant","tool_calls":null}}],` +
		`"usage":{ "prompt_tokens":209,"completion_tokens":397,"total_tokens":606,"prompt_tokens_details":{"cached_tokens":192} }}`
	for _, tc := range []struct {
		name            string
		force, estimate bool
	}{{"raw", false, false}, {"usageModified", false, true}, {"forceFormat", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			w, c, info := compatibleChatContext()
			info.ChannelSetting.ForceFormat = tc.force
			body := grok
			if tc.estimate {
				info.SetEstimatePromptTokens(209)
				body = strings.Replace(body, `"prompt_tokens":209`, `"prompt_tokens":0`, 1)
			}
			usage, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			requireNativeFinishAudit(t, w, c, info)
			if !tc.estimate {
				var original dto.Usage
				require.NoError(t, common.Unmarshal([]byte(gjson.Get(body, "usage").Raw), &original))
				require.Equal(t, &original, usage)
			}
			wire := w.Body.String()
			require.Equal(t, "grok-4.7-build", gjson.Get(wire, "model").String())
			require.Equal(t, "stop", gjson.Get(wire, "choices.0.finish_reason").String())
			require.Equal(t, "209", gjson.Get(wire, "usage.prompt_tokens").Raw)
			if !tc.force && !tc.estimate {
				expected := strings.Replace(grok, `"native_finish_reason":"stop",`, "", 1)
				expected = strings.Replace(expected, `"id":"52300937-..."`, `"id":"chatcmpl-52300937-..."`, 1)
				require.Equal(t, expected, wire)
			}
		})
	}
}

func TestNativeFinishChoiceBoundaries(t *testing.T) {
	for _, raw := range []string{`{}`, `{"choices":null}`, `{"choices":[]}`, `{"choices":{"native_finish_reason":1}}`, ` { "choices" : [null, 1, "str", []] } `} {
		_, c, _ := compatibleChatContext()
		require.Equal(t, raw, string(cleanChatChoices(c, []byte(raw))))
	}
	const before = ` { "choices" : [{"index":0,"message":{"native_finish_reason":"nested"}}, {"index":1,"native_finish_reason":null}],"choices":[{"native_finish_reason":0,"native_finish_reas\u006fn":1}] } `
	const after = ` { "choices" : [{"index":0,"message":{"native_finish_reason":"nested"}}, {"index":1}],"choices":[{}] } `
	_, c, _ := compatibleChatContext()
	require.Equal(t, after, string(cleanChatChoices(c, []byte(before))))
}

func TestNativeFinishDeepSeekPassthrough(t *testing.T) {
	// Recorded response body from pydantic/pydantic-ai, tests/models/cassettes/test_deepseek/test_deepseek_max_tokens_limits_output.yaml.
	const raw = `{"id":"fb9d9afe-386b-4d96-99df-bec7d845a36c","object":"chat.completion","created":1793743868,"model":"deepseek-flash","choices":[{"index":0,"message":{"role":"assistant","content":"Every night, old Elias climbed the "},"logprobs":null,"finish_reason":"length"}],"usage":{"prompt_tokens":15,"completion_tokens":8,"total_tokens":23,"prompt_tokens_details":{"cached_tokens":0},"prompt_cache_hit_tokens":0,"prompt_cache_miss_tokens":15},"system_fingerprint":"bc19ba97cbe016479903222bb1578db6"}`
	w, c, info := compatibleChatContext()
	_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))})
	require.Nil(t, apiErr)
	require.Equal(t, strings.Replace(raw, `"id":"fb9d9afe-386b-4d96-99df-bec7d845a36c"`, `"id":"chatcmpl-fb9d9afe-386b-4d96-99df-bec7d845a36c"`, 1), w.Body.String())
}

func TestNativeFinishStream(t *testing.T) {
	const plain = ` { "choices": [{"delta":{"content":"ok"}}] } `
	const finish = `{"choices":[{"index":0,"delta":{},"finish_reason":"stop","native_finish_reason":"stop"}]}`
	for _, force := range []bool{false, true} {
		w, c, info := compatibleChatContext()
		require.NoError(t, sendStreamData(c, info, plain, false, false))
		require.NoError(t, sendStreamData(c, info, finish, force, false))
		HandleFinalResponse(c, info, "", "", 0, "", "", nil, true)
		frames := strings.Split(w.Body.String(), "\n\n")
		require.Len(t, frames, 4)
		require.Equal(t, "data: "+plain, frames[0])
		payload, ok := strings.CutPrefix(frames[1], "data: ")
		require.True(t, ok)
		require.True(t, gjson.Valid(payload))
		require.Equal(t, "stop", gjson.Get(payload, "choices.0.finish_reason").String())
		require.Equal(t, []string{"data: [DONE]", ""}, frames[2:])
		requireNativeFinishAudit(t, w, c, info)
	}
}
