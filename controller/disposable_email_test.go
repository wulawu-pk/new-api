package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const signupFailureEN = `{"code":"SIGNUP_NOT_COMPLETED","message":"Registration could not be completed. Please try again later.","success":false}`

const disposableEmailMessage = "Temporary email addresses are not supported. Please use a regular email address."

// Execute the account handlers against SQLite, replacing only the PostgreSQL
// disposable lookup result at GORM's row callback. No external database is used.
func setupDisposableEmailController(t *testing.T) *int {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousLanguage := common.DefaultLanguage
	common.DefaultLanguage = "en"
	setupAuthFlowControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserOAuthBinding{}))
	model.DB.Logger = logger.Default.LogMode(logger.Silent)
	previousRegister, previousPassword, previousVerification := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	previousDomain, previousAlias := common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = false, false
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		common.DefaultLanguage = previousLanguage
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = previousRegister, previousPassword, previousVerification
		common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = previousDomain, previousAlias
	})
	calls := new(int)
	require.NoError(t, model.DB.Callback().Row().Before("gorm:row").Register("test:disposable", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "pero_gift_guard.is_disposable") {
			(*calls)++
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("select true")
			tx.Statement.Vars = nil
		}
	}))
	return calls
}

func TestSendEmailVerificationRejectsDisposableBeforeDeliveryAndCode(t *testing.T) {
	calls := setupDisposableEmailController(t)
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
	const email = "person@inbox.mailinator.com"
	// A rejected request must also leave any pre-existing code untouched.
	common.RegisterVerificationCodeWithKey(email, "existing-code", common.EmailVerificationPurpose)
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	mailCalls := 0
	var deliveredCode string
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		mailCalls++
		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		matches := regexp.MustCompile(`<strong>([a-f0-9]{6})</strong>`).FindStringSubmatch(string(body))
		if len(matches) == 2 {
			deliveredCode = matches[1]
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"test-email"}`)), Header: make(http.Header)}, nil
	})
	response := httptest.NewRecorder()
	r := gin.New()
	r.GET("/api/verification", middleware.SignupReply(), SendEmailVerification)
	req := httptest.NewRequest(http.MethodGet, "/api/verification?email=Person%40Inbox.Mailinator.com", nil)
	r.ServeHTTP(response, req)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.True(t, response.Body.String() == signupFailureEN)
	assert.Equal(t, 1, *calls)
	assert.Zero(t, mailCalls)
	assert.True(t, common.VerifyCodeWithKey(email, "existing-code", common.EmailVerificationPurpose), "must not register a replacement code")
	if deliveredCode != "" {
		assert.False(t, common.VerifyCodeWithKey(email, deliveredCode, common.EmailVerificationPurpose))
	}
}

func TestRegisterRejectsDisposableBeforeVerificationAndUserCreation(t *testing.T) {
	for _, code := range []string{"valid-code", "invalid-code"} {
		t.Run(code, func(t *testing.T) {
			calls := setupDisposableEmailController(t)
			const email = "person@mailinator.com"
			common.RegisterVerificationCodeWithKey(email, "valid-code", common.EmailVerificationPurpose)
			t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
			response := httptest.NewRecorder()
			r := gin.New()
			r.POST("/api/user/register", middleware.SignupReply(), Register)
			req := httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(`{"username":"disposable-user","password":"regular-password","email":"Person@Mailinator.com","verification_code":"`+code+`"}`))
			// SQLite lacks the risk function. A browser still reaches email validation;
			// an unidentified client is intentionally stopped earlier during an outage.
			req.Header.Set("User-Agent", "Mozilla/5.0 Chrome/159.0")
			req.Header.Set("Sec-Fetch-Mode", "cors")
			r.ServeHTTP(response, req)
			assert.Equal(t, http.StatusOK, response.Code)
			assert.True(t, response.Body.String() == signupFailureEN)
			assert.Equal(t, 1, *calls)
			var count int64
			require.NoError(t, model.DB.Model(&model.User{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestOAuthSignupRejectsDisposableForBuiltInAndCustomProviders(t *testing.T) {
	for _, custom := range []bool{false, true} {
		name := "built-in"
		if custom {
			name = "custom"
		}
		t.Run(name, func(t *testing.T) {
			calls := setupDisposableEmailController(t)
			var provider oauth.Provider = &authFlowTestOAuthProvider{}
			if custom {
				provider = oauth.NewGenericOAuthProvider(&model.CustomOAuthProvider{Id: 1, Slug: "disposable-test", Name: "Disposable Test", Enabled: true})
			}
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/oauth/disposable-test", nil)
			handleOAuthLogin(c, provider, &oauth.OAuthUser{ProviderUserID: "external-user", Email: "Person@Mailinator.com"}, &oauth.OAuthToken{}, &model.AuthFlow{Payload: `{}`})
			assert.Equal(t, http.StatusOK, response.Code)
			assert.JSONEq(t, `{"success":false,"code":"EMAIL_DISPOSABLE_REJECTED","message":"`+disposableEmailMessage+`","message_key":"`+disposableEmailMessage+`"}`, response.Body.String())
			assert.Equal(t, 1, *calls)
			var users, bindings int64
			require.NoError(t, model.DB.Model(&model.User{}).Count(&users).Error)
			require.NoError(t, model.DB.Model(&model.UserOAuthBinding{}).Count(&bindings).Error)
			assert.Zero(t, users)
			assert.Zero(t, bindings)
		})
	}
}
