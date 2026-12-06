package oauth

import "errors"

// Compatibility types/sentinels retained so core auth/security handlers
// gracefully report pruned third-party OAuth providers as unavailable.
var (
	ErrTelegramOAuthNotConfigured = errors.New("telegram oauth is not enabled")
	ErrTelegramOAuthConflict      = errors.New("telegram oauth provider conflict")
	ErrTelegramOAuthFailed        = errors.New("telegram oauth failed")
	ErrTelegramAccountNotBound    = errors.New("telegram account not bound")
)

const TelegramOAuthFlowContextKey = "telegram_oauth_flow"

type TelegramOAuthFlow struct {
	State         string
	CodeVerifier  string
	CodeChallenge string
	RedirectURI   string
}

func NewTelegramOAuthFlow() (*TelegramOAuthFlow, error) {
	return nil, ErrTelegramOAuthNotConfigured
}

func (f *TelegramOAuthFlow) AuthorizationURL(state string) string {
	return ""
}

func TelegramConfigurationError() error {
	return ErrTelegramOAuthNotConfigured
}

type TrustLevelError struct {
	Required int
	Actual   int
	Message  string
}

func (e *TrustLevelError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "trust level requirement not met"
}
