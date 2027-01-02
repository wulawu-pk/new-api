package service

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func maskTestContext(t *testing.T) *gin.Context {
	t.Helper()
	require.NoError(t, i18n.Init())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Accept-Language", "zh-CN")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-6.1-sol")
	return c
}

func upstreamOpenAIError(status int, message, kind, code string) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{Message: message, Type: kind, Code: code}, status)
}

// Every upstream text below was seen by customers on the live site.
func TestPublicUpstreamErrorHidesUpstreamDetails(t *testing.T) {
	c := maskTestContext(t)
	cases := []struct {
		name       string
		err        *types.NewAPIError
		wantStatus int
		wantType   string
		mustHave   string
	}{
		{"no accounts", upstreamOpenAIError(404, `Model "gpt-6.1-sol" is not supported by any configured account in this group`, "not_found_error", "unknown_error"), 404, "not_found_error", "gpt-6.1-sol"},
		{"resource unavailable", upstreamOpenAIError(404, "The requested resource is unavailable.", "not_found_error", "not_found_error"), 404, "not_found_error", "暂时不可用"},
		{"cloudflare 502", types.NewOpenAIError(errors.New("The origin web server returned an invalid or incomplete response to Cloudflare. This typically indicates the origin is overloaded or misconfigured."), types.ErrorCodeBadResponseStatusCode, 502), 502, "api_error", "服务暂时不可用"},
		{"cloudflare 524", types.NewOpenAIError(errors.New("The origin web server did not return a complete response within the 120-second Proxy Read Timeout window."), types.ErrorCodeBadResponseStatusCode, 524), 504, "api_error", "超时"},
		{"upstream balance", upstreamOpenAIError(403, "Insufficient account balance", "insufficient_quota", "insufficient_balance"), 503, "overloaded_error", "服务暂时不可用"},
		{"upstream balance lowercase", upstreamOpenAIError(403, "insufficient balance", "", ""), 503, "overloaded_error", "服务暂时不可用"},
		{"upstream key", upstreamOpenAIError(401, "Invalid API key", "authentication_error", "invalid_api_key"), 503, "overloaded_error", "服务暂时不可用"},
		{"generic 500", upstreamOpenAIError(500, "The request could not be completed. Please try again later.", "", ""), 500, "api_error", "服务暂时不可用"},
		{"rate limited", upstreamOpenAIError(429, "Rate limit reached for account pool xyz", "rate_limit_error", "rate_limit"), 429, "rate_limit_error", "请求过多"},
		{"html body", types.NewOpenAIError(errors.New("bad response status code 503, body: <!DOCTYPE html><html><title>supergpt</title>"), types.ErrorCodeBadResponseStatusCode, 503), 503, "overloaded_error", "服务暂时不可用"},
		{"claude error", types.WithClaudeError(types.ClaudeError{Type: "overloaded_error", Message: "kiro pool exhausted"}, 529), 502, "api_error", "服务暂时不可用"},
		{"bad request mentions group", upstreamOpenAIError(400, "group gpt-pro does not allow this", "invalid_request_error", ""), 400, "invalid_request_error", "请求被拒绝"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := tc.err.Error()
			got := PublicUpstreamError(c, tc.err)
			oai := got.ToOpenAIError()
			claude := got.ToClaudeError()
			assert.Equal(t, tc.wantStatus, got.StatusCode)
			assert.Equal(t, tc.wantType, oai.Type)
			assert.Equal(t, tc.wantType, claude.Type)
			assert.Contains(t, oai.Message, tc.mustHave)
			for _, leak := range []string{"account", "Cloudflare", "origin", "balance", "pool", "supergpt", "kiro", "group", "<"} {
				assert.NotContains(t, oai.Message, leak)
				assert.NotContains(t, claude.Message, leak)
			}
			assert.Equal(t, original, tc.err.Error(), "the original error used for retries must stay intact")
			assert.Same(t, got, PublicUpstreamError(c, got), "a public error is not rewritten twice")
		})
	}
}

func TestPublicBadRequestMasksShortInternalNames(t *testing.T) {
	c := maskTestContext(t)
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, `{"gpt-6.1-sol":"r7"}`)
	common.SetContextKey(c, constant.ContextKeyChannelName, "mx")
	for _, message := range []string{"Unsupported model r7 for this endpoint", "Request rejected by mx", "Unsupported model cld-pool-7 for this endpoint"} {
		raw := upstreamOpenAIError(400, message, "invalid_request_error", "invalid_model")
		public := PublicUpstreamError(c, raw)
		require.Equal(t, i18n.T(c, i18n.MsgRelayUpstreamInvalidRequest), public.Error())
		require.Equal(t, message, raw.Error())
	}
}

func TestPublicUpstreamErrorKeepsUsefulRequestErrors(t *testing.T) {
	c := maskTestContext(t)
	for _, message := range []string{
		"This model is not supported on the Chat Completions endpoint",
		"Request body must be valid UTF-8 JSON. Send UTF-8 encoded bytes.",
		"max_tokens must be less than or equal to 128000",
		"This model requires adaptive thinking. Omit thinking or set thinking.type=adaptive and configure output_config.effort.",
		"This model does not support forced tool_choice. Use auto or none (tool_choice.type for the Messages API).",
		"Omit thinking or set thinking.type to adaptive or between_tools.",
	} {
		got := PublicUpstreamError(c, upstreamOpenAIError(400, message, "invalid_request_error", "invalid_value"))
		assert.Equal(t, 400, got.StatusCode)
		assert.Equal(t, message, got.Error())
	}
	scrubbed := PublicUpstreamError(c, upstreamOpenAIError(400, "Unsupported parameter: temperature. See https://docs.upstream.example/errors (request id: req_0123456789abcdefghijklmnop)", "invalid_request_error", ""))
	assert.Equal(t, "Unsupported parameter: temperature. See", scrubbed.Error())
}

const (
	sampleRiskNotice  = "This content was flagged for possible biological risk. If this seems wrong, try rephrasing your request. We are continuously refining our work in detecting biological risk, and you can read more about our approach in our blog post: https://openai.com/index/preparing-for-future-ai-capabilities-in-biology"
	sampleUsageNotice = "Invalid prompt: your prompt was flagged as potentially violating our usage policy. Please try again with a different prompt: https://platform.openai.com/docs/guides/reasoning#advice-on-prompting"
)

func TestPublicOpenAIPolicyNotices(t *testing.T) {
	for _, tc := range []struct {
		status        int
		message, kind string
	}{
		{400, sampleRiskNotice, "invalid_request_error"},
		{400, sampleUsageNotice, "invalid_request_error"},
		{502, sampleUsageNotice, "api_error"},
	} {
		for _, lang := range []string{"zh-CN", "en"} {
			c := maskTestContext(t)
			c.Request.Header.Set("Accept-Language", lang)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			body := `{"error":{"message":"` + tc.message + `","code":"private_code","type":"private_type","param":"private_field"}}`
			raw := RelayErrorHandler(c.Request.Context(), &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(body))}, false)
			public := PublicUpstreamError(c, NormalizeViolationFeeError(raw))
			got := public.ToOpenAIError("https://gateway.invalid")
			assert.Equal(t, tc.message, got.Message)
			assert.Equal(t, tc.status, public.StatusCode)
			assert.Equal(t, tc.kind, got.Type)
			assert.Equal(t, tc.kind, got.Code)
			assert.Empty(t, got.Param)
			assert.Equal(t, tc.message, raw.Error())
			assert.Same(t, public, PublicUpstreamError(c, public))
		}
	}
}

func TestPolicyNoticeRequiresAnExactPublicTemplate(t *testing.T) {
	c := maskTestContext(t)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	for _, msg := range []string{
		sampleRiskNotice + "?key=private", sampleUsageNotice + " (request id: secret)",
		strings.Replace(sampleRiskNotice, "openai.com", "openai.com.example.org", 1),
		"channel: " + sampleUsageNotice, "See https://openai.com/",
	} {
		for _, status := range []int{400, 502} {
			plain := PublicUpstreamError(c, upstreamOpenAIError(status, "unknown", "", ""))
			got := PublicUpstreamError(c, upstreamOpenAIError(status, msg, "", ""))
			require.Equal(t, plain.Error(), got.Error())
		}
	}
	for _, status := range []int{401, 402, 403, 404, 429, 500, 503} {
		got := PublicUpstreamError(c, upstreamOpenAIError(status, sampleRiskNotice, "", ""))
		require.NotContains(t, got.Error(), "openai.com")
	}
	fee := upstreamOpenAIError(400, sampleRiskNotice, "", "violation_fee.other")
	fee.MarkUpstream()
	require.NotContains(t, PublicUpstreamError(c, fee).Error(), "openai.com")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	require.NotContains(t, PublicUpstreamError(c, upstreamOpenAIError(400, sampleRiskNotice, "", "")).Error(), "openai.com")
}

func TestGeminiOrdinaryBadRequestAndViolationFeeProvenance(t *testing.T) {
	c := maskTestContext(t)
	want := i18n.T(c, i18n.MsgRelayUpstreamInvalidRequest)
	require.Equal(t, want, PublicUpstreamError(c, upstreamOpenAIError(400, "sub2api rejected value", "invalid", "value")).Error())
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	require.Equal(t, want, PublicUpstreamError(c, upstreamOpenAIError(400, "unexpected dialect", "invalid", "value")).Error())
	for _, raw := range []*types.NewAPIError{upstreamOpenAIError(400, ContentViolatesUsageMarker, "invalid", "value"), upstreamOpenAIError(400, "private violation", "invalid", "violation_fee.other")} {
		raw.MarkUpstream()
		normalized := NormalizeViolationFeeError(NormalizeViolationFeeError(raw))
		require.True(t, normalized.IsUpstream())
		require.True(t, types.IsSkipRetryError(normalized))
		require.Equal(t, want, PublicUpstreamError(c, normalized).Error())
	}
}

func TestPublicUpstreamErrorLeavesLocalErrorsAlone(t *testing.T) {
	c := maskTestContext(t)
	for _, err := range []*types.NewAPIError{
		types.NewErrorWithStatusCode(errors.New("用户额度不足"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden),
		types.NewError(errors.New("分组 claude-kiro 下模型 x 无可用渠道"), types.ErrorCodeModelNotFound),
		types.NewErrorWithStatusCode(errors.New("bad json"), types.ErrorCodeInvalidRequest, http.StatusBadRequest),
		types.NewOpenAIError(errors.New("bad"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden),
	} {
		assert.Same(t, err, PublicUpstreamError(c, err))
	}
}

// The customer's error log carries the neutral message; the upstream text
// stays in admin_info for administrators.
func TestProcessChannelErrorLogsNeutralMessageForCustomers(t *testing.T) {
	previousDB, previousLogDB, previousType := model.DB, model.LOG_DB, common.MainDatabaseType()
	previousErrorLog, previousAutoDisable := constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled
	previousCache, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousType)
		constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled = previousErrorLog, previousAutoDisable
		common.MemoryCacheEnabled, common.RedisEnabled = previousCache, previousRedis
	})
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Log{}))
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	require.NoError(t, model.InitLogDB())
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled = true, false
	user := &model.User{Username: "mask-test", Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(user).Error)

	c := maskTestContext(t)
	c.Set("id", user.Id)
	apiErr := upstreamOpenAIError(403, "Insufficient account balance", "insufficient_quota", "insufficient_balance")
	const streamCause = "private stream detail at https://origin.invalid/connection"
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonHandlerStop, errors.New(streamCause))
	status.RecordError(streamCause)
	ProcessChannelError(c, types.ChannelError{ChannelId: 7, ChannelName: "supergpt-gpt"}, apiErr, &relaycommon.RelayInfo{IsStream: true, StreamStatus: status})

	var logs []*model.Log
	require.NoError(t, database.Where("type = ?", model.LogTypeError).Find(&logs).Error)
	require.Len(t, logs, 1)
	row := logs[0]
	assert.Contains(t, row.Content, "status_code=503")
	assert.Contains(t, row.Content, "服务暂时不可用")
	assert.NotContains(t, row.Content, "balance")
	assert.Contains(t, row.Other, "Insufficient account balance", "admin_info keeps the upstream text")

	customerLogs, _, err := model.GetUserLogs(user.Id, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, customerLogs, 1)
	customer := customerLogs[0]
	require.Equal(t, streamCause, gjson.Get(row.Other, "admin_info.stream_status.end_error").String())
	require.Equal(t, streamCause, gjson.Get(row.Other, "admin_info.stream_status.errors.0").String())
	require.NotContains(t, gjson.Get(row.Other, "stream_status").Raw, streamCause)
	require.Equal(t, "error", gjson.Get(customer.Other, "stream_status.status").String())
	for _, secret := range []string{"end_error", `"errors"`, "private stream detail", "origin.invalid"} {
		require.NotContains(t, customer.Other, secret)
	}
	legacy := `{"stream_status":{"status":"error","end_error":"private stream detail","errors":["https://origin.invalid/connection"]}}`
	require.NoError(t, database.Model(&model.Log{}).Where("id = ?", row.Id).Update("other", legacy).Error)
	old, _, err := model.GetUserLogs(user.Id, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, old, 1)
	require.JSONEq(t, `{"stream_status":{"status":"error"}}`, old[0].Other)
	assert.NotContains(t, customer.Other, "balance")
	assert.NotContains(t, customer.Content, "balance")
	assert.True(t, strings.Contains(customer.Other, `"status_code":503`), customer.Other)
	assert.Equal(t, 403, apiErr.StatusCode, "retry and auto-disable still see the upstream status")

	// The customer log also keeps the same public link, but no private metadata.
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	for _, tc := range []struct {
		status int
		msg    string
	}{{400, sampleRiskNotice}, {502, sampleUsageNotice}} {
		apiErr := upstreamOpenAIError(tc.status, tc.msg, "private_type", "private_code")
		apiErr.MarkUpstream()
		ProcessChannelError(c, types.ChannelError{ChannelId: 7, ChannelName: "private_channel"}, apiErr, &relaycommon.RelayInfo{IsStream: true, StreamStatus: status})
		rows, _, err := model.GetUserLogs(user.Id, model.LogFilter{}, 0, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Contains(t, rows[0].Content, tc.msg)
		require.NotContains(t, rows[0].Other, "admin_info")
		require.NotContains(t, rows[0].Other, "private")
	}
}

// An upstream JSON error whose "code" collides with a local new-api ErrorCode
// (for example "invalid_request" or "access_denied") must still be neutralised.
func TestRelayErrorHandlerUpstreamCodeCollisionStillNeutralised(t *testing.T) {
	c := maskTestContext(t)
	for _, code := range []string{"invalid_request", "access_denied", "prompt_blocked", "channel:invalid_key"} {
		body := `{"error":{"code":"` + code + `","type":"invalid_request_error","message":"supergpt group gemini-ultra balance exhausted"}}`
		resp := &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		apiErr := RelayErrorHandler(c.Request.Context(), resp, false)
		require.True(t, IsUpstreamError(apiErr), "code=%s must be treated as upstream", code)
		public := PublicUpstreamError(c, apiErr)
		assert.Equal(t, http.StatusServiceUnavailable, public.StatusCode)
		assert.NotContains(t, public.Error(), "supergpt")
		assert.NotContains(t, public.Error(), "balance")
	}
}
