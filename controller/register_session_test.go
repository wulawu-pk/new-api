package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const registerSessionBody = `{"username":"signup-user","password":"signup-test-password","email":"signup@example.com","verification_code":"test-code"}`

func setupRegisterSessionTest(t *testing.T) *gin.Engine {
	t.Helper()
	setupAuthFlowControllerTest(t)
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.TwoFA{}, &model.PasskeyCredential{}, &model.Token{}))
	register, passwordRegister, verify := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	domain, alias := common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled
	login, encryption, generate := common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, constant.GenerateDefaultToken
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = false, false
	common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, constant.GenerateDefaultToken = true, false, false
	common.RegisterVerificationCodeWithKey("signup@example.com", "test-code", common.EmailVerificationPurpose)
	t.Cleanup(func() {
		common.DeleteKey("signup@example.com", common.EmailVerificationPurpose)
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = register, passwordRegister, verify
		common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = domain, alias
		common.PasswordLoginEnabled, common.PasswordLoginEncryptionEnabled, constant.GenerateDefaultToken = login, encryption, generate
	})
	router := gin.New()
	router.POST("/api/user/register", Register)
	router.POST("/api/user/login", Login)
	router.GET("/api/user/self", middleware.UserAuth(), GetSelf)
	return router
}

func registerSessionRequest(t *testing.T, router http.Handler, body string) (*httptest.ResponseRecorder, securityEnrollmentResponse) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	return response, result
}

func TestRegisterSessionAuthenticatesNewUser(t *testing.T) {
	router := setupRegisterSessionTest(t)
	constant.GenerateDefaultToken = true
	response, result := registerSessionRequest(t, router, registerSessionBody)
	require.True(t, result.Success, result.Message)
	require.NotEmpty(t, result.Data)
	var data struct {
		service.AuthBundle
		User model.User `json:"user"`
	}
	require.NoError(t, common.Unmarshal(result.Data, &data))
	require.NotEmpty(t, data.AccessToken)
	assert.Equal(t, "Bearer", data.TokenType)
	assert.Positive(t, data.AccessExpiresAt)
	assert.Equal(t, "register", data.Session.LoginMethod)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var refresh *http.Cookie
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == service.RefreshCookieName {
			refresh = cookie
		}
	}
	require.NotNil(t, refresh)
	assert.NotEmpty(t, refresh.Value)
	assert.True(t, refresh.HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, refresh.SameSite)

	var user model.User
	require.NoError(t, model.DB.First(&user, "username = ?", "signup-user").Error)
	assert.Equal(t, user.Id, data.User.Id)
	assert.Equal(t, common.RoleCommonUser, data.User.Role)
	assert.Equal(t, common.UserStatusEnabled, data.User.Status)
	var tokens int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", user.Id).Count(&tokens).Error)
	assert.EqualValues(t, 1, tokens)
	var sessions []model.UserSession
	require.NoError(t, model.DB.Find(&sessions).Error)
	require.Len(t, sessions, 1)
	assert.Equal(t, user.Id, sessions[0].UserID)
	assert.Equal(t, user.AuthVersion, sessions[0].UserAuthVersion)
	assert.Equal(t, data.Session.SID, sessions[0].SID)
	assert.Equal(t, "register", sessions[0].LoginMethod)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.First(&audit, "user_id = ? AND category = ?", user.Id, model.AuditCategoryLogin).Error)
	assert.True(t, audit.Success)
	assert.Equal(t, "register", audit.Other.LoginMethod)

	self := accessTokenRequest(router, http.MethodGet, "/api/user/self", data.AccessToken, "", "")
	require.Equal(t, http.StatusOK, self.Code)
	var profile struct {
		Success bool       `json:"success"`
		Data    model.User `json:"data"`
	}
	require.NoError(t, common.Unmarshal(self.Body.Bytes(), &profile))
	require.True(t, profile.Success)
	assert.Equal(t, user.Id, profile.Data.Id)

	// Existing clients still submit the password login after registration.
	login := httptest.NewRecorder()
	router.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/user/login", strings.NewReader(registerSessionBody)))
	require.Equal(t, http.StatusOK, login.Code)
	var second struct {
		Success bool               `json:"success"`
		Data    service.AuthBundle `json:"data"`
	}
	require.NoError(t, common.Unmarshal(login.Body.Bytes(), &second))
	require.True(t, second.Success)
	assert.NotEmpty(t, second.Data.AccessToken)
	assert.Equal(t, "password", second.Data.Session.LoginMethod)
	assert.NotEqual(t, data.Session.SID, second.Data.Session.SID)
}

func TestRegisterSessionFailurePreservesRegistration(t *testing.T) {
	router := setupRegisterSessionTest(t)
	attempted := false
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("test:register_session_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "user_sessions" {
			attempted = true
			tx.AddError(errors.New("test session creation failure"))
		}
	}))
	response, _ := registerSessionRequest(t, router, registerSessionBody)
	assert.True(t, attempted)
	assert.JSONEq(t, `{"success":true,"message":""}`, response.Body.String())
	var user model.User
	require.NoError(t, model.DB.First(&user, "username = ?", "signup-user").Error)
	assert.Zero(t, user.LastLoginAt)
	assertNoRegisterSession(t, response)
}

func TestRegisterSessionUnavailableAfterInsert(t *testing.T) {
	for _, reason := range []string{"read failure", "disabled user"} {
		t.Run(reason, func(t *testing.T) {
			router := setupRegisterSessionTest(t)
			if reason == "read failure" {
				// Fail the login lookup by the newly assigned ID, leaving the
				// registration checks and the database row itself intact.
				require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("test:signup_read", func(tx *gorm.DB) {
					if user, ok := tx.Statement.Dest.(*model.User); ok && user.Id > 0 {
						tx.AddError(errors.New("test user read failure"))
					}
				}))
			} else {
				require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register("test:signup_disabled", func(tx *gorm.DB) {
					if user, ok := tx.Statement.Dest.(*model.User); ok {
						user.Status = common.UserStatusDisabled
					}
				}))
			}
			response, _ := registerSessionRequest(t, router, registerSessionBody)
			assert.JSONEq(t, `{"success":true,"message":""}`, response.Body.String())
			var user model.User
			require.NoError(t, model.DB.First(&user, "username = ?", "signup-user").Error)
			assert.Zero(t, user.LastLoginAt)
			assertNoRegisterSession(t, response)
		})
	}
}

func TestRegisterSessionRespectsDisabledPasswordLogin(t *testing.T) {
	router := setupRegisterSessionTest(t)
	common.PasswordLoginEnabled = false
	response, result := registerSessionRequest(t, router, registerSessionBody)
	require.True(t, result.Success, result.Message)
	assert.Zero(t, len(result.Data), "registration must not grant a disabled login method")
	assertNoRegisterSession(t, response)
}

func TestRegisterSessionRejectedInput(t *testing.T) {
	for _, test := range []struct {
		name, message string
	}{
		{"duplicate username", "Username already exists or has been deleted"},
		{"incorrect code", "Verification code is incorrect or has expired"},
	} {
		t.Run(test.name, func(t *testing.T) {
			router := setupRegisterSessionTest(t)
			body := registerSessionBody
			if test.name == "duplicate username" {
				require.NoError(t, model.DB.Create(&model.User{Username: "signup-user"}).Error)
			} else {
				body = strings.Replace(body, "test-code", "invalid-code", 1)
			}
			response, result := registerSessionRequest(t, router, body)
			assert.False(t, result.Success)
			assert.Equal(t, test.message, result.MessageKey)
			assert.Empty(t, result.Data)
			assertNoRegisterSession(t, response)
		})
	}
}

func TestRegisterSessionRequiresVerification(t *testing.T) {
	router := setupRegisterSessionTest(t)
	// Provision the factor on the newly assigned ID before login policy runs.
	require.NoError(t, model.DB.Callback().Create().After("gorm:create").Register("test:signup_factor", func(tx *gorm.DB) {
		if user, ok := tx.Statement.Dest.(*model.User); ok {
			tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Create(&model.TwoFA{UserId: user.Id, IsEnabled: true}).Error)
		}
	}))
	response, result := registerSessionRequest(t, router, registerSessionBody)
	require.True(t, result.Success, result.Message)
	require.NotEmpty(t, result.Data)
	var challenge service.LoginChallenge
	require.NoError(t, common.Unmarshal(result.Data, &challenge))
	assert.True(t, challenge.RequireVerification)
	require.NotEmpty(t, challenge.FlowToken)
	assert.Equal(t, []service.VerificationMethodOption{{Method: service.VerificationMethodTwoFA, Available: true}}, challenge.Methods)
	assert.NotContains(t, string(result.Data), `"access_token"`)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var user model.User
	require.NoError(t, model.DB.First(&user, "username = ?", "signup-user").Error)
	flow, err := model.GetAuthFlow(challenge.FlowToken, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeLoginVerification, UserId: user.Id})
	require.NoError(t, err)
	assert.Contains(t, flow.Payload, `"login_method":"register"`)
	assertNoRegisterSession(t, response)
}

func assertNoRegisterSession(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	assert.Empty(t, response.Header().Values("Set-Cookie"))
	var sessions, audits int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&sessions).Error)
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Where("category = ?", model.AuditCategoryLogin).Count(&audits).Error)
	assert.Zero(t, sessions)
	assert.Zero(t, audits)
}
