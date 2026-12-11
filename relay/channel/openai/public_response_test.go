package openai

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesEventsMaskPrivateErrors(t *testing.T) {
	for _, frame := range []string{
		`{"type":"error","code":"private-route","message":"private-route","param":"private-route"}`,
		`{"type":"error","error":{"message":"private-route","code":"private-route","type":"private-route"}}`,
		`{"type":"response.failed","response":{"id":"resp_1","error":{"message":"private-route","code":"private-route"}}}`,
	} {
		wire := string(SanitizeResponsesEvent([]byte(frame), nil, nil))
		require.NotContains(t, wire, "private-route")
		require.Contains(t, wire, `"message"`)
	}
}

func TestSuccessHandlersRemoveProviderFields(t *testing.T) {
	for _, tc := range []struct{ name, payload, path string }{
		{"chat", `"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1}`, "choices.0.message.content"},
		{"image", `"data":[{"b64_json":"ok"}]`, "data.0.b64_json"},
		{"transcription", `"text":"ok"`, "text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, c, info := compatibleChatContext()
			body := `{` + tc.payload + `,"provider":"private-upstream","provider_usage":{"credits":1},"cost":0.25}`
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
			switch tc.name {
			case "chat":
				_, err := OpenaiHandler(c, info, resp)
				require.Nil(t, err)
			case "image":
				_, err := OpenaiImageHandler(c, info, resp)
				require.Nil(t, err)
			case "transcription":
				err, _ := OpenaiSTTHandler(c, resp, info, "json")
				require.Nil(t, err)
			}
			wire := w.Body.String()
			require.Equal(t, "ok", gjson.Get(wire, tc.path).String())
			for _, field := range []string{"provider", "provider_usage", "cost"} {
				require.False(t, gjson.Get(wire, field).Exists(), field)
			}
		})
	}
}
