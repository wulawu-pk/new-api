package middleware

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/pbt"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ============================================================================
// 1. Deleted User's API Key Always Returns 401
//    (commit ceb1d538)
// ============================================================================

func TestPBT_DeletedUserAPIKeyReturns401(t *testing.T) {
	require.NoError(t, i18n.Init())
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(prevMode) })

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLog := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis := common.RedisEnabled
	prevMemCache := common.MemoryCacheEnabled
	prevMaster := common.IsMasterNode
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.IsMasterNode = false
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMain, prevLog)
		common.RedisEnabled = prevRedis
		common.MemoryCacheEnabled = prevMemCache
		common.IsMasterNode = prevMaster
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	router := gin.New()
	router.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })
	router.POST("/v1/messages", TokenAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })
	router.GET("/api/usage/token", TokenAuthReadOnly(), func(c *gin.Context) { c.Status(http.StatusOK) })
	router.GET("/api/log/token", TokenAuthReadOnly(), func(c *gin.Context) { c.Status(http.StatusOK) })

	type deletedKeyCase struct {
		Seq           int
		RawKey        string
		UseSkPrefix   bool
		AuthStyle     int // 0=Bearer, 1=bearer, 2=x-api-key (on /v1/messages)
		HardDelete    bool
		ReadOnlyState int // status for TokenAuthReadOnly
	}

	seq := 0
	pbt.ForAll(t, "deleted_user_api_key_returns_401", 100, func(r *rand.Rand) deletedKeyCase {
		seq++
		return deletedKeyCase{
			Seq:           seq,
			RawKey:        fmt.Sprintf("delk%04d%s", seq, pbt.AlphaNum(r, 12, 24)),
			UseSkPrefix:   pbt.Bool(r),
			AuthStyle:     r.IntN(3),
			HardDelete:    pbt.Bool(r),
			ReadOnlyState: pbt.Pick(r, common.TokenStatusEnabled, common.TokenStatusExpired, common.TokenStatusExhausted),
		}
	}, nil, func(tc deletedKeyCase) error {
		user := &model.User{
			Username: fmt.Sprintf("del_user_%d", tc.Seq),
			Password: "password-placeholder",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    "default",
			AffCode:  fmt.Sprintf("del_aff_%d", tc.Seq),
		}
		if err := db.Create(user).Error; err != nil {
			return err
		}
		tok := &model.Token{
			UserId:         user.Id,
			Name:           fmt.Sprintf("tok_%d", tc.Seq),
			Key:            tc.RawKey,
			Status:         common.TokenStatusEnabled,
			ExpiredTime:    -1,
			RemainQuota:    1000,
			UnlimitedQuota: true,
			Group:          "default",
		}
		if err := db.Create(tok).Error; err != nil {
			return err
		}

		// Delete user (soft-delete via GORM Delete or hard-delete via Unscoped).
		if tc.HardDelete {
			if err := db.Unscoped().Delete(user).Error; err != nil {
				return err
			}
		} else {
			if err := db.Delete(user).Error; err != nil {
				return err
			}
		}

		wireKey := tc.RawKey
		if tc.UseSkPrefix {
			wireKey = "sk-" + tc.RawKey
		}

		// 1) TokenAuth path MUST return 401 (never 200 / 403 / 500).
		path := "/v1/chat/completions"
		if tc.AuthStyle == 2 {
			path = "/v1/messages"
		}
		req := httptest.NewRequest(http.MethodPost, path, nil)
		switch tc.AuthStyle {
		case 0:
			req.Header.Set("Authorization", "Bearer "+wireKey)
		case 1:
			req.Header.Set("Authorization", "bearer "+wireKey)
		case 2:
			req.Header.Set("x-api-key", wireKey)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			return fmt.Errorf("TokenAuth(%s, hardDelete=%v) status=%d, want 401 (body=%s)",
				path, tc.HardDelete, rec.Code, rec.Body.String())
		}

		// 2) TokenAuthReadOnly path MUST also return 401 across non-disabled token states.
		if tc.ReadOnlyState != common.TokenStatusEnabled {
			if err := db.Model(tok).Update("status", tc.ReadOnlyState).Error; err != nil {
				return err
			}
		}
		roPath := "/api/usage/token"
		if tc.Seq%2 == 1 {
			roPath = "/api/log/token"
		}
		roReq := httptest.NewRequest(http.MethodGet, roPath, nil)
		roReq.Header.Set("Authorization", "Bearer "+wireKey)
		roRec := httptest.NewRecorder()
		router.ServeHTTP(roRec, roReq)
		if roRec.Code != http.StatusUnauthorized {
			return fmt.Errorf("TokenAuthReadOnly(%s, state=%d) status=%d, want 401 (body=%s)",
				roPath, tc.ReadOnlyState, roRec.Code, roRec.Body.String())
		}
		return nil
	})
}

// ============================================================================
// 2. CORS Rules: API-Key CORS Never Sends Credentials & SessionCORS Whitelist
// ============================================================================

func TestPBT_CORSRulesAndSessionWhitelist(t *testing.T) {
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(prevMode) })

	apiRouter := gin.New()
	apiRouter.Use(CORS())
	apiRouter.GET("/v1/models", func(c *gin.Context) { c.Status(http.StatusOK) })
	apiRouter.POST("/v1/chat/completions", func(c *gin.Context) { c.Status(http.StatusOK) })

	sessionRouter := gin.New()
	sessionRouter.Use(SessionCORS())
	sessionRouter.GET("/api/user/self", func(c *gin.Context) { c.Status(http.StatusOK) })
	sessionRouter.POST("/api/user/login", func(c *gin.Context) { c.Status(http.StatusOK) })

	allowedSet := make(map[string]bool, len(dashboardAllowedOrigins))
	for _, o := range dashboardAllowedOrigins {
		allowedSet[o] = true
	}

	genOrigin := func(r *rand.Rand) string {
		switch r.IntN(6) {
		case 0:
			return pbt.Pick(r, dashboardAllowedOrigins...)
		case 1:
			// Subdomain lookalike
			return "https://" + pbt.AlphaNum(r, 3, 10) + ".peroai.cc"
		case 2:
			// Prefix/suffix bypass attempts
			return pbt.Pick(r,
				"https://peroai.cc.evil.com",
				"https://evilperoai.cc",
				"http://peroai.cc",
				"https://peroai.cc:8443",
				"https://peroai.cc/",
				"https://localhost:3000",
				"http://localhost:8080",
				"http://127.0.0.1:9999",
				"null",
			)
		case 3:
			return fmt.Sprintf("https://%s.example.com", strings.ToLower(pbt.AlphaNum(r, 3, 12)))
		case 4:
			return fmt.Sprintf("http://%s.test:%d", strings.ToLower(pbt.AlphaNum(r, 3, 8)), pbt.IntRange(r, 1000, 65000))
		default:
			return pbt.Pick(r, dashboardAllowedOrigins...)
		}
	}

	// Property A: API-key CORS() never returns Access-Control-Allow-Credentials: true.
	pbt.ForAll(t, "api_key_cors_never_allows_credentials", 200, func(r *rand.Rand) struct {
		Origin    string
		Preflight bool
		Method    string
	} {
		return struct {
			Origin    string
			Preflight bool
			Method    string
		}{
			Origin:    genOrigin(r),
			Preflight: pbt.Bool(r),
			Method:    pbt.Pick(r, http.MethodGet, http.MethodPost),
		}
	}, nil, func(tc struct {
		Origin    string
		Preflight bool
		Method    string
	}) error {
		path := "/v1/models"
		if tc.Method == http.MethodPost {
			path = "/v1/chat/completions"
		}
		reqMethod := tc.Method
		if tc.Preflight {
			reqMethod = http.MethodOptions
		}
		req := httptest.NewRequest(reqMethod, path, nil)
		req.Header.Set("Origin", tc.Origin)
		if tc.Preflight {
			req.Header.Set("Access-Control-Request-Method", tc.Method)
		}
		rec := httptest.NewRecorder()
		apiRouter.ServeHTTP(rec, req)

		if cred := rec.Header().Get("Access-Control-Allow-Credentials"); cred != "" {
			return fmt.Errorf("API-key CORS returned Allow-Credentials=%q for origin=%q", cred, tc.Origin)
		}
		if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != "*" {
			return fmt.Errorf("API-key CORS returned Allow-Origin=%q, want '*' for origin=%q", acao, tc.Origin)
		}
		return nil
	})

	// Property B: SessionCORS() strictly allows credentials ONLY for exact whitelist origins.
	pbt.ForAll(t, "session_cors_strict_whitelist", 200, func(r *rand.Rand) struct {
		Origin    string
		Preflight bool
	} {
		return struct {
			Origin    string
			Preflight bool
		}{
			Origin:    genOrigin(r),
			Preflight: pbt.Bool(r),
		}
	}, nil, func(tc struct {
		Origin    string
		Preflight bool
	}) error {
		reqMethod := http.MethodGet
		if tc.Preflight {
			reqMethod = http.MethodOptions
		}
		req := httptest.NewRequest(reqMethod, "/api/user/self", nil)
		req.Header.Set("Origin", tc.Origin)
		if tc.Preflight {
			req.Header.Set("Access-Control-Request-Method", http.MethodGet)
		}
		rec := httptest.NewRecorder()
		sessionRouter.ServeHTTP(rec, req)

		acao := rec.Header().Get("Access-Control-Allow-Origin")
		acac := rec.Header().Get("Access-Control-Allow-Credentials")
		if allowedSet[tc.Origin] {
			if acao != tc.Origin {
				return fmt.Errorf("whitelisted origin=%q got ACAO=%q, want exact match", tc.Origin, acao)
			}
			if acac != "true" {
				return fmt.Errorf("whitelisted origin=%q got ACAC=%q, want 'true'", tc.Origin, acac)
			}
		} else {
			if acao != "" {
				return fmt.Errorf("untrusted origin=%q unexpectedly got ACAO=%q", tc.Origin, acao)
			}
			if acac == "true" {
				return fmt.Errorf("untrusted origin=%q unexpectedly got ACAC=true", tc.Origin)
			}
		}
		return nil
	})
}

// ============================================================================
// 3. Request Logger Masks code= & Sensitive Query Params Without Mutating URL
// ============================================================================

func TestPBT_RequestLoggerMasksCodeAndSensitiveQueryParams(t *testing.T) {
	prevMode, prevWriter := gin.Mode(), gin.DefaultWriter
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		gin.SetMode(prevMode)
		gin.DefaultWriter = prevWriter
	})

	type logCase struct {
		Path        string
		CodeKey     string
		CodeSecret  string
		ExtraKey    string
		ExtraSecret string
		SafeVal     string
		IsOAuth     bool
	}

	pbt.ForAll(t, "request_logger_masks_code_query_param", 200, func(r *rand.Rand) logCase {
		isOAuth := pbt.Bool(r)
		var path string
		if isOAuth {
			path = pbt.Pick(r, "/api/oauth/github", "/api/oauth/oidc", "/oauth/callback", "/%61pi/oauth/linuxdo")
		} else {
			path = pbt.Pick(r, "/api/user/bind", "/v1/models", "/api/callback/verify", "/api/auth/exchange")
		}
		return logCase{
			Path:        path,
			CodeKey:     pbt.Pick(r, "code", "CODE", "Code", "%63ode"),
			CodeSecret:  "secretcode_" + pbt.AlphaNum(r, 12, 24),
			ExtraKey:    pbt.Pick(r, "key", "token", "api_key", "state"),
			ExtraSecret: "secretval_" + pbt.AlphaNum(r, 12, 24),
			SafeVal:     "safe_" + pbt.AlphaNum(r, 4, 10),
			IsOAuth:     isOAuth,
		}
	}, nil, func(tc logCase) error {
		var out bytes.Buffer
		gin.DefaultWriter = &out

		router := gin.New()
		SetUpLogger(router)

		rawQuery := fmt.Sprintf("%s=%s&%s=%s&page=%s",
			tc.CodeKey, url.QueryEscape(tc.CodeSecret),
			tc.ExtraKey, url.QueryEscape(tc.ExtraSecret),
			url.QueryEscape(tc.SafeVal),
		)
		target := tc.Path + "?" + rawQuery
		req := httptest.NewRequest(http.MethodGet, target, nil)
		origRawQuery := req.URL.RawQuery

		var handlerSawQuery string
		router.NoRoute(func(c *gin.Context) {
			handlerSawQuery = c.Request.URL.RawQuery
			c.Status(http.StatusOK)
		})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		logged := out.String()
		// 1) Handler must still receive the original unredacted query string.
		if handlerSawQuery != origRawQuery {
			return fmt.Errorf("handler query mutated: got %q, want %q", handlerSawQuery, origRawQuery)
		}
		// 2) code= secret MUST NEVER appear in the log output.
		if strings.Contains(logged, tc.CodeSecret) {
			return fmt.Errorf("code= secret %q leaked into access log: %s", tc.CodeSecret, logged)
		}
		// 3) OAuth routes must strip the entire query string (including state & safe params).
		if tc.IsOAuth {
			if strings.Contains(logged, "?") || strings.Contains(logged, tc.ExtraSecret) {
				return fmt.Errorf("OAuth route leaked query into log: %s", logged)
			}
		} else {
			// Non-OAuth routes must still mask key/token/api_key and preserve safe params.
			if tc.ExtraKey != "state" && strings.Contains(logged, tc.ExtraSecret) {
				return fmt.Errorf("sensitive param %s=%q leaked into access log: %s", tc.ExtraKey, tc.ExtraSecret, logged)
			}
			if !strings.Contains(logged, "page="+tc.SafeVal) {
				return fmt.Errorf("safe query param page=%s lost in access log: %s", tc.SafeVal, logged)
			}
		}
		return nil
	})
}

// ============================================================================
// 4. Auth Cache Integrity Prevents Redis Privilege Escalation
// ============================================================================

func TestPBT_AuthCacheIntegrityPreventsPrivilegeEscalation(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(prevMode) })

	_, redisClient := useRateLimitMiniRedis(t)

	// Create two users (common & admin) and a disabled user once, then run 100
	// randomized tampering trials against Redis cache entries.
	commonLegacy := "pbt-cache-common-legacy"
	commonUser := createMiddlewarePATUser(t, "pbt-cache-common", commonLegacy)
	commonBundle, err := service.CreateLoginSession(commonUser.Id, "password", "127.0.0.1", "pbt")
	require.NoError(t, err)
	commonPAT, _ := createMiddlewareScopedToken(t, commonUser.Id, 0, "profile:read", "user:read")

	adminLegacy := "pbt-cache-admin-legacy"
	adminUser := createMiddlewarePATUser(t, "pbt-cache-admin", adminLegacy)
	require.NoError(t, model.DB.Model(adminUser).Update("role", common.RoleAdminUser).Error)
	adminBundle, err := service.CreateLoginSession(adminUser.Id, "password", "127.0.0.1", "pbt")
	require.NoError(t, err)
	adminPAT, _ := createMiddlewareScopedToken(t, adminUser.Id, 0, "profile:read", "user:read")

	disabledLegacy := "pbt-cache-disabled-legacy"
	disabledUser := createMiddlewarePATUser(t, "pbt-cache-disabled", disabledLegacy)
	require.NoError(t, model.DB.Model(disabledUser).Update("status", common.UserStatusDisabled).Error)
	disabledPAT, _ := createMiddlewareScopedToken(t, disabledUser.Id, 0, "profile:read")

	router := gin.New()
	router.GET("/api/perf-metrics", RootAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/api/user/", AdminAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/api/user/self", UserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"id": c.GetInt("id"), "role": c.GetInt("role")})
	})

	type tamperCase struct {
		Subject    int // 0=commonUser, 1=adminUser, 2=disabledUser
		CredKind   int // 0=JWT, 1=PAT, 2=legacy
		TamperMode int // 0=set Role=Root, 1=set Role=Root+fake MAC, 2=delete MAC+set Role=Root, 3=set Status=Enabled+Role=Root
		FakeMAC    string
	}

	pbt.ForAll(t, "auth_cache_integrity_blocks_tampering", 100, func(r *rand.Rand) tamperCase {
		return tamperCase{
			Subject:    r.IntN(3),
			CredKind:   r.IntN(3),
			TamperMode: r.IntN(4),
			FakeMAC:    pbt.AlphaNum(r, 8, 64),
		}
	}, nil, func(tc tamperCase) error {
		var userID, trueRole int
		var token string
		switch tc.Subject {
		case 0:
			userID, trueRole = commonUser.Id, common.RoleCommonUser
			token = []string{commonBundle.AccessToken, commonPAT, commonLegacy}[tc.CredKind]
		case 1:
			userID, trueRole = adminUser.Id, common.RoleAdminUser
			token = []string{adminBundle.AccessToken, adminPAT, adminLegacy}[tc.CredKind]
		default:
			userID, trueRole = disabledUser.Id, common.RoleCommonUser
			// Disabled user can't mint a fresh session; test PAT or legacy token.
			token = []string{disabledPAT, disabledPAT, disabledLegacy}[tc.CredKind]
		}

		cacheKey := fmt.Sprintf("user:%d", userID)
		ctx := t.Context()
		switch tc.TamperMode {
		case 0:
			_ = redisClient.HSet(ctx, cacheKey, "Role", common.RoleRootUser).Err()
		case 1:
			_ = redisClient.HSet(ctx, cacheKey, "Role", common.RoleRootUser, "CacheMAC", tc.FakeMAC).Err()
		case 2:
			_ = redisClient.HDel(ctx, cacheKey, "CacheMAC").Err()
			_ = redisClient.HSet(ctx, cacheKey, "Role", common.RoleRootUser).Err()
		case 3:
			_ = redisClient.HSet(ctx, cacheKey, "Status", common.UserStatusEnabled, "Role", common.RoleRootUser, "CacheMAC", tc.FakeMAC).Err()
		}

		// Neither common nor admin nor disabled may ever reach RootAuth!
		rootResp := middlewareBearerRequest(router, "/api/perf-metrics", token)
		if rootResp.Code == http.StatusNoContent || rootResp.Code == http.StatusOK {
			return fmt.Errorf("privilege escalation to RootAuth for subject=%d tamper=%d: status=%d", tc.Subject, tc.TamperMode, rootResp.Code)
		}

		// Common and disabled users may never reach AdminAuth!
		if tc.Subject == 0 || tc.Subject == 2 {
			adminResp := middlewareBearerRequest(router, "/api/user/", token)
			if adminResp.Code == http.StatusNoContent || adminResp.Code == http.StatusOK {
				return fmt.Errorf("privilege escalation to AdminAuth for subject=%d tamper=%d: status=%d", tc.Subject, tc.TamperMode, adminResp.Code)
			}
		}

		// Self endpoint: disabled user stays unauthorized (401), active users report their true DB role.
		selfResp := middlewareBearerRequest(router, "/api/user/self", token)
		if tc.Subject == 2 {
			if selfResp.Code != http.StatusUnauthorized {
				return fmt.Errorf("disabled user bypassed UserAuth under cache tamper=%d: status=%d", tc.TamperMode, selfResp.Code)
			}
			return nil
		}
		if selfResp.Code != http.StatusOK {
			return fmt.Errorf("valid user failed self check after cache tamper=%d: status=%d body=%s", tc.TamperMode, selfResp.Code, selfResp.Body.String())
		}
		var body struct {
			ID   int `json:"id"`
			Role int `json:"role"`
		}
		if err := common.Unmarshal(selfResp.Body.Bytes(), &body); err != nil {
			return err
		}
		if body.ID != userID || body.Role != trueRole {
			return fmt.Errorf("tampered role leaked: got id=%d role=%d, want id=%d role=%d", body.ID, body.Role, userID, trueRole)
		}
		return nil
	})
}

// ============================================================================
// 5. Read-Only Query Rate Limit Uses Independent Budget From Critical Bucket
//    (commit b89f1ade)
// ============================================================================

func TestPBT_ReadOnlyQueryRateLimitIndependentBudget(t *testing.T) {
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(prevMode) })

	_, _ = useRateLimitMiniRedis(t)
	prevCriticalEnabled := common.CriticalRateLimitEnable
	prevCriticalNum := common.CriticalRateLimitNum
	prevCriticalDur := common.CriticalRateLimitDuration
	t.Cleanup(func() {
		common.CriticalRateLimitEnable = prevCriticalEnabled
		common.CriticalRateLimitNum = prevCriticalNum
		common.CriticalRateLimitDuration = prevCriticalDur
	})

	type rlCase struct {
		IPOctet    int
		RQLimit    int
		RQDuration int64
		CTLimit    int
		CTDuration int64
		ExtraBurst int
	}

	seq := 0
	pbt.ForAll(t, "readonly_query_rate_limit_independent_budget", 100, func(r *rand.Rand) rlCase {
		seq++
		return rlCase{
			IPOctet:    seq,
			RQLimit:    pbt.IntRange(r, 1, 8),
			RQDuration: pbt.Int64Range(r, 15, 300),
			CTLimit:    pbt.IntRange(r, 1, 5),
			CTDuration: pbt.Int64Range(r, 30, 600),
			ExtraBurst: pbt.IntRange(r, 1, 4),
		}
	}, nil, func(tc rlCase) error {
		prevRQEnable := common.ReadOnlyQueryRateLimitEnable
		prevRQNum := common.ReadOnlyQueryRateLimitNum
		prevRQDur := common.ReadOnlyQueryRateLimitDuration
		common.ReadOnlyQueryRateLimitEnable = true
		common.ReadOnlyQueryRateLimitNum = tc.RQLimit
		common.ReadOnlyQueryRateLimitDuration = tc.RQDuration
		common.CriticalRateLimitEnable = true
		common.CriticalRateLimitNum = tc.CTLimit
		common.CriticalRateLimitDuration = tc.CTDuration
		defer func() {
			common.ReadOnlyQueryRateLimitEnable = prevRQEnable
			common.ReadOnlyQueryRateLimitNum = prevRQNum
			common.ReadOnlyQueryRateLimitDuration = prevRQDur
		}()

		router := gin.New()
		if err := router.SetTrustedProxies(nil); err != nil {
			return err
		}
		router.GET("/usage", ReadOnlyQueryRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })
		router.GET("/critical", CriticalRateLimit(), func(c *gin.Context) { c.Status(http.StatusOK) })

		remoteAddr := fmt.Sprintf("198.51.%d.%d:4444", (tc.IPOctet/200)+1, (tc.IPOctet%200)+1)

		// Exhaust read-only query bucket.
		for i := 0; i < tc.RQLimit; i++ {
			if code := performRateLimitRequest(router, "/usage", remoteAddr).Code; code != http.StatusOK {
				return fmt.Errorf("usage req %d/%d got %d, want 200", i+1, tc.RQLimit, code)
			}
		}
		for i := 0; i < tc.ExtraBurst; i++ {
			rec := performRateLimitRequest(router, "/usage", remoteAddr)
			if rec.Code != http.StatusTooManyRequests {
				return fmt.Errorf("over-budget usage req got %d, want 429", rec.Code)
			}
			ra, err := strconv.ParseInt(rec.Header().Get("Retry-After"), 10, 64)
			if err != nil || ra <= 0 || ra > tc.RQDuration {
				return fmt.Errorf("invalid Retry-After=%q for duration=%d", rec.Header().Get("Retry-After"), tc.RQDuration)
			}
		}

		// Critical bucket for the exact same IP MUST remain completely untouched.
		for i := 0; i < tc.CTLimit; i++ {
			if code := performRateLimitRequest(router, "/critical", remoteAddr).Code; code != http.StatusOK {
				return fmt.Errorf("critical req %d/%d blocked after RQ exhaustion: got %d, want 200", i+1, tc.CTLimit, code)
			}
		}
		if code := performRateLimitRequest(router, "/critical", remoteAddr).Code; code != http.StatusTooManyRequests {
			return fmt.Errorf("critical req beyond limit got %d, want 429", code)
		}
		return nil
	})
}
