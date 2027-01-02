package service

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// peroai fork: customers must not learn who the upstream is or how it is
// run (account pools, balances, its CDN). Upstream errors are therefore
// rewritten into neutral messages where they leave the relay: the client
// response and the customer-visible error log. Retry, auto-disable and the
// admin log keep the original error, which is only replaced at those exits.

// localErrorCodes are produced by new-api itself and stay unchanged even when
// they ride on an OpenAI-shaped error.
var localErrorCodes = map[types.ErrorCode]bool{
	types.ErrorCodeInsufficientUserQuota:      true,
	types.ErrorCodePreConsumeTokenQuotaFailed: true,
	types.ErrorCodeInvalidRequest:             true,
	types.ErrorCodeSensitiveWordsDetected:     true,
	types.ErrorCodeCountTokenFailed:           true,
	types.ErrorCodeModelPriceError:            true,
	types.ErrorCodeReadRequestBodyFailed:      true,
	types.ErrorCodeConvertRequestFailed:       true,
	types.ErrorCodeBadRequestBody:             true,
	types.ErrorCodeAccessDenied:               true,
	types.ErrorCodePromptBlocked:              true,
	types.ErrorCodeGetChannelFailed:           true,
	types.ErrorCodeGenRelayInfoFailed:         true,
}

// IsUpstreamError reports whether err carries text that came from an upstream.
func IsUpstreamError(err *types.NewAPIError) bool {
	if err == nil || err.IsPublic() {
		return false
	}
	if err.IsUpstream() {
		return true
	}
	code := err.GetErrorCode()
	if localErrorCodes[code] || strings.HasPrefix(string(code), "channel:") || IsViolationFeeCode(code) {
		return false
	}
	switch err.GetErrorType() {
	case types.ErrorTypeOpenAIError, types.ErrorTypeClaudeError, types.ErrorTypeGeminiError,
		types.ErrorTypeRerankError, types.ErrorTypeUpstreamError, types.ErrorTypeMidjourneyError:
		return true
	}
	return false
}

var (
	upstreamURLPattern         = regexp.MustCompile(`(?i)\b(?:https?|wss?)://\S+`)
	upstreamEmailPattern       = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	upstreamRequestIDPattern   = regexp.MustCompile(`(?i)\s*\((?:request|req|trace)[ _-]?id:?[^)]*\)`)
	upstreamLongIDPattern      = regexp.MustCompile(`\b[A-Za-z0-9_-]{24,}\b`)
	upstreamHTMLPattern        = regexp.MustCompile(`(?i)<\s*(?:html|!doctype|head|body|title)\b`)
	upstreamSpacePattern       = regexp.MustCompile(`\s{2,}`)
	publicParameterLimit       = regexp.MustCompile(`^(?:max_tokens|max_completion_tokens|max_output_tokens|temperature|top_p) must be (?:less than or equal to|greater than or equal to|less than|greater than) [0-9]+(?:\.[0-9]+)?\.?$`)
	publicUnsupportedParameter = regexp.MustCompile(`^Unsupported parameter: (?:temperature|top_p|stop|seed|logprobs|top_logprobs|max_tokens|max_completion_tokens|reasoning_effort)\.(?: See)?$`)
)

// upstreamIdentityWords mark a message that talks about how the upstream is
// operated rather than about the customer's request.
var upstreamIdentityWords = []string{
	"supergpt", "sub2api", "cloudflare", "origin web server", "cf-ray", "account", "channel", "group", "balance",
	"quota", "credit", "api key", "apikey", "api_key", "token is invalid", "subscription", "billing",
	"proxy", "kiro", "ccmax", "账号", "账户", "帐号", "余额", "额度", "渠道", "分组", "号池", "上游", "密钥", "令牌",
}

// scrubUpstreamText keeps a request-level upstream message (bad parameter,
// context too long, unsupported endpoint) when it reveals nothing about the
// upstream, and reports false otherwise.
func scrubUpstreamText(message string) (string, bool) {
	if upstreamHTMLPattern.MatchString(message) {
		return "", false
	}
	text := upstreamRequestIDPattern.ReplaceAllString(message, "")
	text = upstreamURLPattern.ReplaceAllString(text, "")
	text = upstreamEmailPattern.ReplaceAllString(text, "")
	text = upstreamLongIDPattern.ReplaceAllString(text, "")
	text = strings.TrimSpace(upstreamSpacePattern.ReplaceAllString(text, " "))
	if text == "" || len(text) > 600 {
		return "", false
	}
	lower := strings.ToLower(text)
	for _, word := range upstreamIdentityWords {
		if strings.Contains(lower, word) {
			return "", false
		}
	}
	// Only fixed protocol diagnostics and numeric bounds are safe to echo.
	// Free-form substitutions can contain short, unconfigured routing names.
	switch text {
	case "This model is not supported on the Chat Completions endpoint", "Request body must be valid UTF-8 JSON. Send UTF-8 encoded bytes.",
		// Claude protocol hints seen in production error logs; they name no upstream and tell
		// the customer exactly which request field to change.
		"This model requires adaptive thinking. Omit thinking or set thinking.type=adaptive and configure output_config.effort.",
		"This model does not support forced tool_choice. Use auto or none (tool_choice.type for the Messages API).",
		"Omit thinking or set thinking.type to adaptive or between_tools.":
		return text, true
	}
	if publicParameterLimit.MatchString(text) || publicUnsupportedParameter.MatchString(text) {
		return text, true
	}
	return "", false
}

func isModelNotFoundText(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{"not supported by any", "model_not_found", "model not found", "does not exist", "no such model", "unknown model", "requested resource is unavailable", "not found"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// Match the entire public notice before URL scrubbing. The link is part of
// the template, not an allow-list for arbitrary content on the same host.
func isPublicPolicyNotice(c *gin.Context, err *types.NewAPIError) bool {
	if (err.StatusCode != http.StatusBadRequest && err.StatusCode != http.StatusBadGateway) ||
		c == nil || common.GetContextKeyInt(c, constant.ContextKeyChannelType) != constant.ChannelTypeOpenAI ||
		err.GetErrorType() != types.ErrorTypeOpenAIError || IsViolationFeeCode(err.GetErrorCode()) || err.GetErrorCode() == "gemini_upstream_error" {
		return false
	}
	switch strings.TrimSpace(err.Error()) {
	case "This content was flagged for possible biological risk. If this seems wrong, try rephrasing your request. We are continuously refining our work in detecting biological risk, and you can read more about our approach in our blog post: https://openai.com/index/preparing-for-future-ai-capabilities-in-biology",
		"Invalid prompt: your prompt was flagged as potentially violating our usage policy. Please try again with a different prompt: https://platform.openai.com/docs/guides/reasoning#advice-on-prompting":
		return true
	}
	return false
}

// PublicUpstreamError returns the error a customer may see. Errors produced by
// new-api itself are returned unchanged; upstream errors become a new error
// with a neutral message, a standard type/code and, where the upstream status
// would reveal its internals (401/402/403, Cloudflare 52x), a neutral status.
func PublicUpstreamError(c *gin.Context, err *types.NewAPIError) *types.NewAPIError {
	if !IsUpstreamError(err) {
		return err
	}
	var model string
	if c != nil {
		model = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	}
	original := err.Error()
	status := err.StatusCode
	var message, kind string
	switch {
	case isPublicPolicyNotice(c, err):
		message, kind = strings.TrimSpace(original), "invalid_request_error"
		if status == http.StatusBadGateway {
			kind = "api_error"
		}
	case status == http.StatusTooManyRequests:
		message, kind = i18n.T(c, i18n.MsgRelayUpstreamRateLimited), "rate_limit_error"
	case status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden:
		status, message, kind = http.StatusServiceUnavailable, i18n.T(c, i18n.MsgRelayUpstreamUnavailable), "overloaded_error"
	case status == http.StatusNotFound || (status >= 400 && status < 500 && isModelNotFoundText(original)):
		status, message, kind = http.StatusNotFound, i18n.T(c, i18n.MsgRelayUpstreamModelUnavailable, map[string]any{"Model": model}), "not_found_error"
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || status == 524:
		status, message, kind = http.StatusGatewayTimeout, i18n.T(c, i18n.MsgRelayUpstreamTimeout), "api_error"
	case status >= 400 && status < 500:
		kind = "invalid_request_error"
		gemini := err.GetErrorType() == types.ErrorTypeGeminiError || (c != nil && (common.GetContextKeyInt(c, constant.ContextKeyChannelType) == constant.ChannelTypeGemini ||
			(c.Request != nil && c.Request.URL != nil && strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/"))))
		if gemini || err.GetErrorCode() == "gemini_upstream_error" || IsViolationFeeCode(err.GetErrorCode()) {
			message = i18n.T(c, i18n.MsgRelayUpstreamInvalidRequest)
		} else if text, ok := scrubUpstreamText(original); ok {
			message = text
		} else {
			message = i18n.T(c, i18n.MsgRelayUpstreamInvalidRequest)
		}
	default:
		if status < 500 || status > 511 {
			status = http.StatusBadGateway
		}
		message, kind = i18n.T(c, i18n.MsgRelayUpstreamUnavailable), "api_error"
		if status == http.StatusServiceUnavailable {
			kind = "overloaded_error"
		}
	}
	public := types.WithOpenAIError(types.OpenAIError{Message: message, Type: kind, Code: kind}, status)
	public.MarkPublic()
	return public
}
