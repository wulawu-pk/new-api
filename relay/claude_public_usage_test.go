package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Exercise transport handlers with redacted recorded traffic, including both
// conversion directions and the advanced-custom dispatch used by real routes.
func TestClaudePublicUsageReplay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	replay := func(t *testing.T, data []byte, source, target types.RelayFormat, stream, buffered, custom bool) ([]byte, *dto.Usage) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		info := &rc.RelayInfo{RelayFormat: target, FinalRequestRelayFormat: source, RequestURLPath: "/v1/messages", OriginModelName: "claude-fixture", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "claude-fixture"}, IsStream: stream && !buffered, ShouldIncludeUsage: true, DisablePing: true, StartTime: time.Now(), ClaudeConvertInfo: &rc.ClaudeConvertInfo{LastMessagesType: rc.LastMessageTypeNone}}
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}
		if stream {
			resp.Header.Set("Content-Type", "text/event-stream")
		} else {
			resp.Header.Set("Content-Type", "application/json")
		}
		var usage *dto.Usage
		var apiErr *types.NewAPIError
		if custom {
			converter, path := relayconvert.ConverterClaudeMessagesToOpenAIChat, "/v1/chat/completions"
			if source == types.RelayFormatOpenAIResponses {
				converter, path = relayconvert.ConverterClaudeMessagesToOpenAIResponses, "/v1/responses"
			}
			info.ChannelOtherSettings.AdvancedCustom = &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/messages", UpstreamPath: path, Converter: converter}}}
			a := &advancedcustom.Adaptor{}
			a.Init(info)
			value, e := a.DoResponse(c, resp, info)
			apiErr = e
			if value != nil {
				usage = value.(*dto.Usage)
			}
		} else {
			switch source {
			case types.RelayFormatClaude:
				value, e := (&claude.Adaptor{}).DoResponse(c, resp, info)
				apiErr = e
				if value != nil {
					usage = value.(*dto.Usage)
				}
			case types.RelayFormatOpenAI:
				if stream {
					usage, apiErr = openai.OaiStreamHandler(c, info, resp)
				} else {
					usage, apiErr = openai.OpenaiHandler(c, info, resp)
				}
			case types.RelayFormatOpenAIResponses:
				if buffered {
					usage, apiErr = openai.OaiResponsesToChatBufferedStreamHandler(c, info, resp)
				} else if stream {
					usage, apiErr = openai.OaiResponsesToChatStreamHandler(c, info, resp)
				} else {
					usage, apiErr = openai.OaiResponsesToChatHandler(c, info, resp)
				}
			}
		}
		require.Nil(t, apiErr)
		require.Equal(t, 200, w.Code)
		require.NotEmpty(t, w.Body.Bytes())
		require.NotNil(t, usage)
		require.Positive(t, usage.TotalTokens)
		require.NotNil(t, usage.BillingUsage, "settlement snapshot must survive customer projection")
		for _, key := range []string{"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "billing_usage", "provider_usage"} {
			assert.NotContains(t, w.Body.String(), `"`+key+`"`)
		}
		return bytes.Clone(w.Body.Bytes()), usage
	}
	for _, name := range []string{"nonstream_text.json", "nonstream_tool.json", "stream_text.sse", "stream_tool.sse"} {
		t.Run(name, func(t *testing.T) {
			data, e := os.ReadFile(filepath.Join("testdata", "claude_public", name))
			require.NoError(t, e)
			stream := strings.HasSuffix(name, ".sse")
			seed := func(raw []byte, path string) []byte {
				if !gjson.GetBytes(raw, path).IsObject() {
					return raw
				}
				for key, count := range map[string]int{"cache_creation_input_tokens": 24, "cache_read_input_tokens": 13, "cache_creation.ephemeral_5m_input_tokens": 11, "cache_creation.ephemeral_1h_input_tokens": 13, "claude_cache_creation_5_m_tokens": 11, "claude_cache_creation_1_h_tokens": 13} {
					var err error
					raw, err = sjson.SetBytes(raw, path+"."+key, count)
					require.NoError(t, err)
				}
				return raw
			}
			if stream {
				var out []byte
				for line := range bytes.SplitSeq(data, []byte("\n")) {
					if bytes.HasPrefix(line, []byte("data: ")) {
						raw := seed(line[6:], "message.usage")
						raw = seed(raw, "usage")
						line = append([]byte("data: "), raw...)
					}
					out = append(out, line...)
					out = append(out, '\n')
				}
				data = out
			} else {
				data = seed(data, "usage")
			}
			_, native := replay(t, data, types.RelayFormatClaude, types.RelayFormatClaude, stream, false, false)
			for _, source := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
				t.Run(string(source), func(t *testing.T) {
					upstream, original := replay(t, data, types.RelayFormatClaude, source, stream, false, false)
					assert.Equal(t, native.BillingUsage, original.BillingUsage)
					// Model an internal relay upstream that serializes its settlement
					// snapshot. Public output from the first leg has already removed it.
					expectedSnapshot := dto.CloneBillingUsage(original.BillingUsage)
					expectedSnapshot.ClaudeUsage.ClaudeCacheCreation5mTokens = 11
					expectedSnapshot.ClaudeUsage.ClaudeCacheCreation1hTokens = 13
					snapshot, err := common.Marshal(expectedSnapshot)
					require.NoError(t, err)
					inject := func(raw []byte) []byte {
						path := "usage"
						if source == types.RelayFormatOpenAIResponses && stream {
							path = "response.usage"
						}
						if !gjson.GetBytes(raw, path).IsObject() {
							return raw
						}
						for key, value := range map[string][]byte{"billing_usage": snapshot, "claude_cache_creation_5_m_tokens": []byte("11"), "claude_cache_creation_1_h_tokens": []byte("13")} {
							raw, err = sjson.SetRawBytes(raw, path+"."+key, value)
							require.NoError(t, err)
						}
						return raw
					}
					if stream {
						var out []byte
						for line := range bytes.SplitSeq(upstream, []byte("\n")) {
							if bytes.HasPrefix(line, []byte("data: ")) {
								line = append([]byte("data: "), inject(line[6:])...)
							}
							out = append(out, line...)
							out = append(out, '\n')
						}
						upstream = out
					} else {
						upstream = inject(upstream)
					}
					for _, custom := range []bool{false, true} {
						t.Run(map[bool]string{false: "direct", true: "advancedcustom"}[custom], func(t *testing.T) {
							customer, usage := replay(t, upstream, source, types.RelayFormatClaude, stream, false, custom)
							expected := original.BillingUsage.ClaudeUsage
							assert.Equal(t, expected.InputTokens+expected.CacheCreationInputTokens+expected.CacheReadInputTokens+expected.OutputTokens, usage.TotalTokens)
							assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
							assert.Equal(t, expectedSnapshot, usage.BillingUsage)
							assert.Equal(t, 11, usage.ClaudeCacheCreation5mTokens)
							assert.Equal(t, 13, usage.ClaudeCacheCreation1hTokens)
							t.Logf("customer %d bytes internal cache=11/13 snapshot=%s", len(customer), snapshot)
							if stream {
								for line := range bytes.SplitSeq(customer, []byte("\n")) {
									if bytes.HasPrefix(line, []byte("data: ")) && (gjson.GetBytes(line[6:], "usage").Exists() || gjson.GetBytes(line[6:], "message.usage").Exists()) {
										t.Logf("customer frame %s", line[6:])
									}
								}
							} else {
								t.Logf("customer usage=%s", gjson.GetBytes(customer, "usage").Raw)
							}
						})
					}
					if stream && source == types.RelayFormatOpenAIResponses {
						t.Run("buffered", func(t *testing.T) {
							customer, usage := replay(t, upstream, source, types.RelayFormatClaude, true, true, false)
							assert.Equal(t, expectedSnapshot, usage.BillingUsage)
							assert.Equal(t, 11, usage.ClaudeCacheCreation5mTokens)
							assert.Equal(t, 13, usage.ClaudeCacheCreation1hTokens)
							t.Logf("buffered customer usage=%s", gjson.GetBytes(customer, "usage").Raw)
						})
					}
				})
			}
		})
	}
}

func TestClaudePublicUsageRetainsInternalBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	usage := &dto.ClaudeUsage{InputTokens: 101, OutputTokens: 7, CacheCreationInputTokens: 24, CacheReadInputTokens: 13, ClaudeCacheCreation5mTokens: 11, ClaudeCacheCreation1hTokens: 13, CacheCreation: &dto.ClaudeCacheCreationUsage{Ephemeral5mInputTokens: 11, Ephemeral1hInputTokens: 13}}
	usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(usage)
	before, e := common.Marshal(usage)
	require.NoError(t, e)
	for _, kind := range []string{"message_start", "message_delta"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		frame := dto.ClaudeResponse{Type: kind, Usage: usage}
		if kind == "message_start" {
			frame.Usage = nil
			frame.Message = &dto.ClaudeMediaMessage{Type: "message", Usage: usage}
		}
		require.NoError(t, helper.ClaudeData(c, frame))
		for _, key := range []string{"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "billing_usage"} {
			assert.NotContains(t, w.Body.String(), `"`+key+`"`)
		}
		after, e := common.Marshal(usage)
		require.NoError(t, e)
		assert.Equal(t, string(before), string(after))
		assert.Equal(t, 11, usage.BillingUsage.ClaudeUsage.GetCacheCreation5mTokens())
		assert.Equal(t, 13, usage.BillingUsage.ClaudeUsage.GetCacheCreation1hTokens())
	}
	// Non-zero cache splits also travel through the native->chat->Claude path.
	input := `{"id":"fixture-id","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":` + string(before) + `}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	info := &rc.RelayInfo{RelayFormat: types.RelayFormatClaude, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "claude-fixture"}}
	returned, apiErr := claude.ClaudeHandler(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(input))}, info)
	require.Nil(t, apiErr)
	require.NotNil(t, returned.BillingUsage)
	assert.Equal(t, 11, returned.ClaudeCacheCreation5mTokens)
	assert.Equal(t, 13, returned.ClaudeCacheCreation1hTokens)
	assert.Equal(t, 11, returned.BillingUsage.ClaudeUsage.GetCacheCreation5mTokens())
	assert.Equal(t, 13, returned.BillingUsage.ClaudeUsage.GetCacheCreation1hTokens())
	assert.Equal(t, int64(11), gjson.Get(w.Body.String(), "usage.cache_creation.ephemeral_5m_input_tokens").Int())
}
