package controller

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/pbt"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ============================================================================
// 1. No Implicit "default" Token Group Constraint
// ============================================================================

func TestPBT_TokenRequiresExplicitSelectableGroup(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := openTokenControllerTestDB(t)
	migrateTokenControllerTestDB(t, db)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	require.NoError(t, db.Create(&model.User{
		Id: 1, Username: "pbt-group-owner", Password: "placeholder",
		Group: "vip", Status: common.UserStatusEnabled, AffCode: "pbt-group-owner",
	}).Error)

	// Explicitly configure selectable groups WITHOUT "default".
	prevUsable := setting.UserUsableGroups2JSONString()
	prevRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"vip":"VIP","pro":"Pro","ultra":"Ultra"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"vip":1,"pro":1.5,"ultra":2}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(prevUsable))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(prevRatios))
	})

	selectable := map[string]bool{"vip": true, "pro": true, "ultra": true}
	seed := seedToken(t, db, 1, "existing-group-tok", "pbtgrpseed0123456789")
	require.NoError(t, db.Model(seed).Update("group", "vip").Error)

	type groupCase struct {
		Seq       int
		HasField  bool
		GroupName string
	}

	seq := 0
	pbt.ForAll(t, "token_no_default_group_constraint", 120, func(r *rand.Rand) groupCase {
		seq++
		switch r.IntN(5) {
		case 0:
			return groupCase{Seq: seq, HasField: false}
		case 1:
			return groupCase{Seq: seq, HasField: true, GroupName: ""}
		case 2:
			return groupCase{Seq: seq, HasField: true, GroupName: "default"}
		case 3:
			return groupCase{Seq: seq, HasField: true, GroupName: pbt.Pick(r, "vip", "pro", "ultra")}
		default:
			return groupCase{Seq: seq, HasField: true, GroupName: "ghost-" + pbt.AlphaNum(r, 3, 8)}
		}
	}, nil, func(tc groupCase) error {
		wantOK := tc.HasField && selectable[tc.GroupName]

		// 1) AddToken
		addBody := map[string]any{
			"name":            fmt.Sprintf("pbt-add-%d", tc.Seq),
			"expired_time":    -1,
			"unlimited_quota": true,
		}
		if tc.HasField {
			addBody["group"] = tc.GroupName
		}
		ctx, rec := newAuthenticatedContext(t, http.MethodPost, "/api/token/", addBody, 1)
		AddToken(ctx)
		addResp := decodeAPIResponse(t, rec)
		if addResp.Success != wantOK {
			return fmt.Errorf("AddToken(has=%v group=%q) success=%v, want %v (msg=%s)",
				tc.HasField, tc.GroupName, addResp.Success, wantOK, addResp.Message)
		}

		// 2) UpdateToken (PUT)
		before := reloadToken(t, seed.Id)
		updBody := map[string]any{
			"id":              seed.Id,
			"name":            before.Name,
			"expired_time":    -1,
			"unlimited_quota": true,
		}
		if tc.HasField {
			updBody["group"] = tc.GroupName
		}
		ctx, rec = newAuthenticatedContext(t, http.MethodPut, "/api/token/", updBody, 1)
		UpdateToken(ctx)
		updResp := decodeAPIResponse(t, rec)
		if updResp.Success != wantOK {
			return fmt.Errorf("UpdateToken(has=%v group=%q) success=%v, want %v (msg=%s)",
				tc.HasField, tc.GroupName, updResp.Success, wantOK, updResp.Message)
		}
		after := reloadToken(t, seed.Id)
		if wantOK {
			if after.Group != tc.GroupName {
				return fmt.Errorf("UpdateToken persisted group=%q, want %q", after.Group, tc.GroupName)
			}
		} else if after.Group != before.Group {
			return fmt.Errorf("rejected UpdateToken mutated group from %q to %q", before.Group, after.Group)
		}
		return nil
	})
}

// ============================================================================
// 2. PATCH Partial Update & Quota CAS
//    (commits 7e5beb9d, 11471dab, d3413789)
// ============================================================================

func TestPBT_PatchTokenPartialUpdateAndQuotaCAS(t *testing.T) {
	setupTokenUpdateCASTest(t)
	tok := seedToken(t, model.DB, 1, "patch-init", "pbtpatchcas012345678")

	type patchCase struct {
		Seq            int
		InitialQuota   int
		ConcurrentSpend int
		NewName        string
		NewQuota       int
		AllowBalance   bool
		Mode           int // 0=non-quota partial patch, 1=quota change missing expected, 2=quota change stale expected, 3=quota change matching expected
	}

	seq := 0
	pbt.ForAll(t, "patch_token_partial_update_and_quota_cas", 120, func(r *rand.Rand) patchCase {
		seq++
		initQ := pbt.IntRange(r, 100, 10000)
		spend := pbt.IntRange(r, 1, 90)
		newQ := pbt.IntRange(r, 50, 20000)
		if newQ == initQ || newQ == initQ-spend {
			newQ += 17
		}
		return patchCase{
			Seq:             seq,
			InitialQuota:    initQ,
			ConcurrentSpend: spend,
			NewName:         "pbt-name-" + pbt.AlphaNum(r, 3, 10),
			NewQuota:        newQ,
			AllowBalance:    pbt.Bool(r),
			Mode:            r.IntN(4),
		}
	}, nil, func(tc patchCase) error {
		origName := fmt.Sprintf("orig-%d", tc.Seq)
		liveQuota := tc.InitialQuota - tc.ConcurrentSpend
		if err := model.DB.Model(tok).Updates(map[string]any{
			"name":                   origName,
			"status":                 common.TokenStatusEnabled,
			"remain_quota":           liveQuota,
			"unlimited_quota":        false,
			"allow_user_quota_query": !tc.AllowBalance,
		}).Error; err != nil {
			return err
		}

		switch tc.Mode {
		case 0:
			// Partial non-quota patch must NOT overwrite concurrent quota spend.
			resp, _, raw := patchTokenForTest(t, tok.Id, 1, map[string]any{
				"name":                   tc.NewName,
				"allow_user_quota_query": tc.AllowBalance,
			})
			if !resp.Success {
				return fmt.Errorf("non-quota patch failed: %s", resp.Message)
			}
			stored := reloadToken(t, tok.Id)
			if stored.Name != tc.NewName || stored.AllowUserQuotaQuery != tc.AllowBalance {
				return fmt.Errorf("partial patch didn't persist fields: name=%q allow=%v", stored.Name, stored.AllowUserQuotaQuery)
			}
			if stored.RemainQuota != liveQuota {
				return fmt.Errorf("partial patch clobbered live remain_quota=%d to %d", liveQuota, stored.RemainQuota)
			}
			if strings.Contains(raw, tok.Key) {
				return fmt.Errorf("PATCH response leaked raw token key")
			}

		case 1:
			// Quota change without expected_remain_quota must fail and write nothing.
			resp, _, _ := patchTokenForTest(t, tok.Id, 1, map[string]any{
				"name":         tc.NewName,
				"remain_quota": tc.NewQuota,
			})
			if resp.Success {
				return fmt.Errorf("quota PATCH without expected succeeded")
			}
			stored := reloadToken(t, tok.Id)
			if stored.Name != origName || stored.RemainQuota != liveQuota {
				return fmt.Errorf("failed PATCH wrote partial state: name=%q quota=%d", stored.Name, stored.RemainQuota)
			}

		case 2:
			// Quota change with stale expected_remain_quota (before concurrent spend) -> token_conflict, writes nothing.
			resp, extra, _ := patchTokenForTest(t, tok.Id, 1, map[string]any{
				"name":                     tc.NewName,
				"remain_quota":             tc.NewQuota,
				"expected_remain_quota":    tc.InitialQuota,
				"expected_unlimited_quota": false,
			})
			if resp.Success || extra.Code != "token_conflict" {
				return fmt.Errorf("stale quota PATCH got success=%v code=%q, want conflict", resp.Success, extra.Code)
			}
			stored := reloadToken(t, tok.Id)
			if stored.Name != origName || stored.RemainQuota != liveQuota {
				return fmt.Errorf("conflicted PATCH mutated row: name=%q quota=%d (want %q/%d)", stored.Name, stored.RemainQuota, origName, liveQuota)
			}

		case 3:
			// Quota change with matching expected_remain_quota succeeds atomically.
			resp, _, _ := patchTokenForTest(t, tok.Id, 1, map[string]any{
				"name":                     tc.NewName,
				"remain_quota":             tc.NewQuota,
				"expected_remain_quota":    liveQuota,
				"expected_unlimited_quota": false,
			})
			if !resp.Success {
				return fmt.Errorf("matching quota PATCH failed: %s", resp.Message)
			}
			stored := reloadToken(t, tok.Id)
			if stored.Name != tc.NewName || stored.RemainQuota != tc.NewQuota {
				return fmt.Errorf("matching quota PATCH persisted name=%q quota=%d, want %q/%d", stored.Name, stored.RemainQuota, tc.NewName, tc.NewQuota)
			}
		}
		return nil
	})
}

// ============================================================================
// 3. Legacy PUT Unchanged Quota Preservation & CAS
//    (commits 11471dab, 019bae7a)
// ============================================================================

func TestPBT_LegacyPutPreservesUnchangedQuotaAndCAS(t *testing.T) {
	opened := seedLegacyEditToken(t, "pbtlegacyput012345")

	type putCase struct {
		Seq             int
		OpenedQuota     int
		ConcurrentSpend int
		NewName         string
		Mode            int // 0=unchanged quota with expected preserves concurrent spend, 1=omitted expected with diff quota rejected, 2=omitted expected with matching quota succeeds
	}

	seq := 0
	pbt.ForAll(t, "legacy_put_unchanged_quota_preservation", 120, func(r *rand.Rand) putCase {
		seq++
		openedQ := pbt.IntRange(r, 200, 10000)
		spend := pbt.IntRange(r, 1, 150)
		return putCase{
			Seq:             seq,
			OpenedQuota:     openedQ,
			ConcurrentSpend: spend,
			NewName:         "legacy-" + pbt.AlphaNum(r, 3, 10),
			Mode:            r.IntN(3),
		}
	}, nil, func(tc putCase) error {
		origName := fmt.Sprintf("before-%d", tc.Seq)
		liveQuota := tc.OpenedQuota - tc.ConcurrentSpend
		if err := changeTokenRow(opened.Id, map[string]any{
			"name":            origName,
			"remain_quota":    tc.OpenedQuota,
			"unlimited_quota": false,
			"allow_ips":       "",
			"model_limits":    "gpt-a",
		}); err != nil {
			return err
		}
		snap := reloadToken(t, opened.Id)

		// Concurrent spend lands while the editor form is open.
		if err := changeTokenRow(opened.Id, map[string]any{"remain_quota": liveQuota}); err != nil {
			return err
		}

		switch tc.Mode {
		case 0:
			// Editor submits unchanged quota (remain_quota == expected_remain_quota == OpenedQuota):
			// rename succeeds AND concurrent liveQuota in DB is preserved.
			body := legacyFullEdit(&snap, map[string]any{"name": tc.NewName})
			resp, _ := putTokenForTest(t, "/api/token/", 1, body)
			if !resp.Success {
				return fmt.Errorf("legacy PUT with unchanged quota failed: %s", resp.Message)
			}
			stored := reloadToken(t, opened.Id)
			if stored.Name != tc.NewName {
				return fmt.Errorf("legacy PUT name=%q, want %q", stored.Name, tc.NewName)
			}
			if stored.RemainQuota != liveQuota {
				return fmt.Errorf("legacy PUT clobbered concurrent spend: got %d, want %d", stored.RemainQuota, liveQuota)
			}

		case 1:
			// Legacy PUT without expected_* when submitted quota differs from live DB row -> refused, writes nothing.
			body := legacyFullEdit(&snap, map[string]any{"name": tc.NewName})
			delete(body, "expected_remain_quota")
			delete(body, "expected_unlimited_quota")
			_, extra := putTokenForTest(t, "/api/token/", 1, body)
			if extra.Success || extra.Code != "token_quota_expected_required" {
				return fmt.Errorf("PUT without expected quota got success=%v code=%q, want token_quota_expected_required", extra.Success, extra.Code)
			}
			stored := reloadToken(t, opened.Id)
			if stored.Name != origName || stored.RemainQuota != liveQuota {
				return fmt.Errorf("rejected PUT mutated row: name=%q quota=%d", stored.Name, stored.RemainQuota)
			}

		case 2:
			// Legacy PUT without expected_* when submitted quota equals live DB row -> succeeds and preserves quota.
			fresh := reloadToken(t, opened.Id)
			body := legacyFullEdit(&fresh, map[string]any{"name": tc.NewName})
			delete(body, "expected_remain_quota")
			delete(body, "expected_unlimited_quota")
			resp, _ := putTokenForTest(t, "/api/token/", 1, body)
			if !resp.Success {
				return fmt.Errorf("PUT without expected on matching quota failed: %s", resp.Message)
			}
			stored := reloadToken(t, opened.Id)
			if stored.Name != tc.NewName || stored.RemainQuota != liveQuota {
				return fmt.Errorf("PUT persisted name=%q quota=%d, want %q/%d", stored.Name, stored.RemainQuota, tc.NewName, liveQuota)
			}
		}
		return nil
	})
}

// ============================================================================
// 4. Turnstile Secret Never Returned in Plaintext & Guard Invariants
//    (commits 86fe3f56, 24085fa6, 452ee5fc)
// ============================================================================

func TestPBT_TurnstileSecretNeverLeakedAndGuards(t *testing.T) {
	setupTurnstileOptionTest(t, false, "", "")

	type turnstileCase struct {
		SiteKey   string
		SecretKey string
		Blank     bool
	}

	pbt.ForAll(t, "turnstile_secret_never_leaked_and_enable_guard", 150, func(r *rand.Rand) turnstileCase {
		blank := r.IntN(4) == 0
		var secret string
		if blank {
			secret = pbt.Pick(r, "", " ", "   ", "\t\n")
		} else {
			secret = "0x4AAA" + pbt.AlphaNum(r, 12, 32)
		}
		site := ""
		if pbt.Bool(r) {
			site = "0x4SITE" + pbt.AlphaNum(r, 8, 20)
		}
		return turnstileCase{SiteKey: site, SecretKey: secret, Blank: blank}
	}, nil, func(tc turnstileCase) error {
		common.TurnstileCheckEnabled = false
		common.TurnstileSiteKey = tc.SiteKey
		common.TurnstileSecretKey = tc.SecretKey
		common.OptionMapRWMutex.Lock()
		common.OptionMap["TurnstileSiteKey"] = tc.SiteKey
		common.OptionMap["TurnstileSecretKey"] = tc.SecretKey
		common.OptionMapRWMutex.Unlock()

		// 1) GetOptions MUST NEVER leak the raw secret or expose the TurnstileSecretKey entry.
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
		GetOptions(c)
		body := rec.Body.String()
		if strings.Contains(body, `"key":"TurnstileSecretKey"`) {
			return fmt.Errorf("GetOptions exposed TurnstileSecretKey entry")
		}
		if !tc.Blank && strings.Contains(body, tc.SecretKey) {
			return fmt.Errorf("GetOptions leaked plaintext TurnstileSecretKey %q", tc.SecretKey)
		}
		wantConfigured := fmt.Sprintf(`"key":"TurnstileSecretKeyConfigured","value":"%t"`, !tc.Blank)
		if !strings.Contains(body, wantConfigured) {
			return fmt.Errorf("GetOptions missing %s in %s", wantConfigured, body)
		}

		// 2) TurnstileSecretKeyConfigured is strictly read-only.
		if putTurnstileOption(t, `{"key":"TurnstileSecretKeyConfigured","value":"true"}`) {
			return fmt.Errorf("TurnstileSecretKeyConfigured accepted PUT")
		}

		// 3) Enabling TurnstileCheckEnabled succeeds iff BOTH site & secret keys are non-blank.
		wantEnableOK := strings.TrimSpace(tc.SiteKey) != "" && strings.TrimSpace(tc.SecretKey) != ""
		gotEnableOK := putTurnstileOption(t, `{"key":"TurnstileCheckEnabled","value":true}`)
		if gotEnableOK != wantEnableOK {
			return fmt.Errorf("enable Turnstile(site=%q, blankSecret=%v) got %v, want %v", tc.SiteKey, tc.Blank, gotEnableOK, wantEnableOK)
		}
		if common.TurnstileCheckEnabled != wantEnableOK {
			return fmt.Errorf("TurnstileCheckEnabled state=%v, want %v", common.TurnstileCheckEnabled, wantEnableOK)
		}
		return nil
	})
}

// ============================================================================
// 5. Signup Offer Status Handles Arbitrary Weird Inputs Safely
//    (commit c15bf011)
// ============================================================================

func TestPBT_SignupOfferStatusSafeForArbitraryInputs(t *testing.T) {
	prevDBType := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		common.SetMainDatabaseType(prevDBType)
		gin.SetMode(prevMode)
	})

	engine := gin.New()
	engine.GET("/api/signup-offer/status", GetSignupOfferStatus)

	allowedStatuses := map[string]bool{
		"available": true,
		"full":      true,
		"inactive":  true,
		"unknown":   true,
	}

	pbt.ForAll(t, "signup_offer_arbitrary_inputs_safe", 200, func(r *rand.Rand) string {
		switch r.IntN(6) {
		case 0:
			return ""
		case 1:
			// Oversized (> 32 bytes)
			return pbt.AlphaNum(r, 33, 128)
		case 2:
			// SQLi / path traversal / header injection / control chars
			return pbt.Pick(r,
				"' OR 1=1 --",
				"\x00\x01\r\n",
				"../../../etc/passwd",
				"<script>alert(1)</script>",
				"%%20%%00",
				"aff&extra=1",
			)
		case 3:
			return pbt.UTF8String(r, 1, 40)
		case 4:
			return pbt.AlphaNum(r, 1, 32)
		default:
			return strings.Repeat("a", 32)
		}
	}, nil, func(aff string) error {
		target := "/api/signup-offer/status"
		if aff != "" {
			target += "?aff=" + url.QueryEscape(aff)
		}
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			return fmt.Errorf("aff=%q got HTTP %d, want 200", aff, rec.Code)
		}
		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		if err := common.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			return fmt.Errorf("invalid JSON for aff=%q: %v (%s)", aff, err, rec.Body.String())
		}
		if !payload.Success {
			return fmt.Errorf("success=false for aff=%q", aff)
		}
		if len(payload.Data) != 1 {
			return fmt.Errorf("expected exactly 1 data key (no user/campaign leakage), got %v", payload.Data)
		}
		status, ok := payload.Data["status"].(string)
		if !ok || !allowedStatuses[status] {
			return fmt.Errorf("invalid status %v for aff=%q", payload.Data["status"], aff)
		}
		if (len(aff) == 0 || len(aff) > 32) && status != signupOfferUnknown {
			return fmt.Errorf("len(aff)=%d returned %q, want %q", len(aff), status, signupOfferUnknown)
		}
		return nil
	})
}

// ============================================================================
// 6. Epay Notify Callback Validation: Signature, PID, Method & Amount
//    (commit 1aeae294)
// ============================================================================

func TestPBT_EpayNotifyValidatesSignaturePidMethodAndAmount(t *testing.T) {
	confirmPaymentComplianceForTest(t)
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLog := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis := common.RedisEnabled
	prevPayAddr := operation_setting.PayAddress
	prevEpayID := operation_setting.EpayId
	prevEpayKey := operation_setting.EpayKey
	prevPayMethods := operation_setting.PayMethods

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TopUp{}, &model.Log{}))
	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())

	operation_setting.PayAddress = "https://pay.peroai.cc"
	operation_setting.EpayId = "merchant_pbt"
	operation_setting.EpayKey = "epay_secret_pbt_key"
	operation_setting.PayMethods = []map[string]string{
		{"name": "USDT-TRC20", "type": "usdt.trc20"},
		{"name": "USDT-BEP20", "type": "usdt.bep20"},
	}

	t.Cleanup(func() {
		gin.SetMode(prevMode)
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.SetDatabaseTypes(prevMain, prevLog)
		common.RedisEnabled = prevRedis
		operation_setting.PayAddress = prevPayAddr
		operation_setting.EpayId = prevEpayID
		operation_setting.EpayKey = prevEpayKey
		operation_setting.PayMethods = prevPayMethods
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	router := gin.New()
	router.Any("/api/user/epay/notify", EpayNotify)

	sendNotify := func(method string, params map[string]string) string {
		values := url.Values{}
		for k, v := range params {
			values.Set(k, v)
		}
		var req *http.Request
		if method == http.MethodPost {
			req = httptest.NewRequest(http.MethodPost, "/api/user/epay/notify", strings.NewReader(values.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			req = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify?"+values.Encode(), nil)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Body.String()
	}

	type epayCase struct {
		Seq        int
		Coins      int64
		CreditQ    int64
		HTTPMethod string
		Fault      int // 0=valid, 1=wrong pid, 2=disabled method, 3=wrong money, 4=bad sign
		MoneyFmt   int // 0="N", 1="N.0", 2="N.00"
	}

	seq := 0
	pbt.ForAll(t, "epay_notify_validation", 100, func(r *rand.Rand) epayCase {
		seq++
		return epayCase{
			Seq:        seq,
			Coins:      pbt.Int64Range(r, 1, 500),
			CreditQ:    pbt.Int64Range(r, 1000, 5_000_000),
			HTTPMethod: pbt.Pick(r, http.MethodGet, http.MethodPost),
			Fault:      r.IntN(5),
			MoneyFmt:   r.IntN(3),
		}
	}, nil, func(tc epayCase) error {
		user := &model.User{
			Username: fmt.Sprintf("epay_u_%d", tc.Seq),
			Password: "p",
			Status:   common.UserStatusEnabled,
			Quota:    100,
			AffCode:  fmt.Sprintf("epay_aff_%d", tc.Seq),
		}
		if err := db.Create(user).Error; err != nil {
			return err
		}
		tradeNo := fmt.Sprintf("PBTTRADE%05d", tc.Seq)
		order := &model.TopUp{
			UserId:          user.Id,
			TradeNo:         tradeNo,
			PaymentProvider: model.PaymentProviderEpay,
			PaymentMethod:   "usdt.trc20",
			Status:          common.TopUpStatusPending,
			CreateTime:      time.Now().Unix(),
			Money:           float64(tc.Coins),
			Amount:          tc.Coins,
			CreditQuota:     tc.CreditQ,
		}
		if err := order.Insert(); err != nil {
			return err
		}

		pid := operation_setting.EpayId
		payType := "usdt.bep20"
		moneyStr := []string{
			fmt.Sprintf("%d", tc.Coins),
			fmt.Sprintf("%d.0", tc.Coins),
			fmt.Sprintf("%d.00", tc.Coins),
		}[tc.MoneyFmt]

		switch tc.Fault {
		case 1:
			pid = "other_merchant_" + strconv.Itoa(tc.Seq)
		case 2:
			payType = "alipay" // not in enabled PayMethods
		case 3:
			moneyStr = fmt.Sprintf("%d.01", tc.Coins)
		}

		rawParams := map[string]string{
			"pid":          pid,
			"type":         payType,
			"out_trade_no": tradeNo,
			"trade_no":     "GW" + tradeNo,
			"name":         "TUC",
			"money":        moneyStr,
			"trade_status": epay.StatusTradeSuccess,
			"sign_type":    "MD5",
		}
		signed, err := epay.GenerateParamsWithError(rawParams, operation_setting.EpayKey)
		if err != nil {
			return err
		}
		if tc.Fault == 4 {
			signed["sign"] = "deadbeef000000000000000000000000"
		}

		body := sendNotify(tc.HTTPMethod, signed)
		var reloadedUser model.User
		if err := db.First(&reloadedUser, user.Id).Error; err != nil {
			return err
		}

		if tc.Fault != 0 {
			if body != "fail" {
				return fmt.Errorf("fault=%d got body=%q, want 'fail'", tc.Fault, body)
			}
			if reloadedUser.Quota != 100 {
				return fmt.Errorf("fault=%d unexpectedly credited quota: got %d, want 100", tc.Fault, reloadedUser.Quota)
			}
			return nil
		}

		if body != "success" {
			return fmt.Errorf("valid callback got body=%q, want 'success'", body)
		}
		wantQuota := 100 + int(tc.CreditQ)
		if reloadedUser.Quota != wantQuota {
			return fmt.Errorf("valid callback quota=%d, want %d", reloadedUser.Quota, wantQuota)
		}
		// Replay must also return "success" and NOT double-credit.
		if replay := sendNotify(tc.HTTPMethod, signed); replay != "success" {
			return fmt.Errorf("duplicate callback got %q, want 'success'", replay)
		}
		if err := db.First(&reloadedUser, user.Id).Error; err != nil {
			return err
		}
		if reloadedUser.Quota != wantQuota {
			return fmt.Errorf("duplicate callback double-credited: got %d, want %d", reloadedUser.Quota, wantQuota)
		}
		return nil
	})
}

// ============================================================================
// 7. Crypto USD Rate Bounds [3, 15] & Whole-Coin Quote Monotonicity
// ============================================================================

func TestPBT_CryptoUsdRateBoundsAndQuoteMonotonicity(t *testing.T) {
	// Property A: cryptoCoinOf only accepts usdt.* / usdc.* (case-insensitive).
	pbt.ForAll(t, "crypto_coin_of_classification", 200, func(r *rand.Rand) struct {
		Method   string
		WantCoin string
	} {
		switch r.IntN(4) {
		case 0:
			prefix := pbt.Pick(r, "usdt", "USDT", "Usdt")
			chain := pbt.Pick(r, "trc20", "bep20", "erc20", "polygon", pbt.AlphaNum(r, 2, 8))
			return struct{ Method, WantCoin string }{prefix + "." + chain, "usdt"}
		case 1:
			prefix := pbt.Pick(r, "usdc", "USDC", "Usdc")
			chain := pbt.Pick(r, "solana", "erc20", "base", pbt.AlphaNum(r, 2, 8))
			return struct{ Method, WantCoin string }{prefix + "." + chain, "usdc"}
		case 2:
			// Bare coin without ".chain" is NOT a coin-priced method.
			return struct{ Method, WantCoin string }{pbt.Pick(r, "usdt", "usdc", "alipay", "wxpay", ""), ""}
		default:
			other := pbt.Pick(r, "trx", "eth", "btc", "sol", pbt.AlphaNum(r, 3, 6))
			return struct{ Method, WantCoin string }{other + ".trc20", ""}
		}
	}, nil, func(tc struct{ Method, WantCoin string }) error {
		if got := cryptoCoinOf(tc.Method); got != tc.WantCoin {
			return fmt.Errorf("cryptoCoinOf(%q)=%q, want %q", tc.Method, got, tc.WantCoin)
		}
		return nil
	})

	// Property B: fetchCryptoCNYRate accepts rate iff rate in [cryptoRateMin(3), cryptoRateMax(15)].
	var currentRate float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"tether":{"cny":%.6f}}`, currentRate)
	}))
	oldURL, oldNow := cryptoRateURL, cryptoRateNow
	cryptoRateURL = srv.URL
	resetCryptoRateState()
	t.Cleanup(func() {
		srv.Close()
		cryptoRateURL, cryptoRateNow = oldURL, oldNow
		resetCryptoRateState()
	})

	pbt.ForAll(t, "crypto_rate_bounds_3_to_15", 150, func(r *rand.Rand) float64 {
		switch r.IntN(5) {
		case 0:
			return pbt.Pick(r, 0.0, -5.0, 2.999, 3.0, 15.0, 15.001, 100.0)
		case 1:
			return r.Float64() * 2.99 // strictly below 3
		case 2:
			return 15.01 + r.Float64()*50.0 // strictly above 15
		default:
			return 3.0 + r.Float64()*12.0 // inside [3, 15]
		}
	}, nil, func(rate float64) error {
		currentRate = rate
		got, err := fetchCryptoCNYRate(context.Background(), "tether")
		inBand := rate >= cryptoRateMin && rate <= cryptoRateMax
		if inBand {
			if err != nil {
				return fmt.Errorf("in-band rate %.6f rejected: %v", rate, err)
			}
			if got.LessThan(decimal.NewFromFloat(cryptoRateMin)) || got.GreaterThan(decimal.NewFromFloat(cryptoRateMax)) {
				return fmt.Errorf("returned rate %s outside [3,15]", got)
			}
		} else {
			if err == nil {
				return fmt.Errorf("out-of-band rate %.6f accepted as %s", rate, got)
			}
		}
		return nil
	})

	// Property C: Whole-coin quote monotonicity & exact floor formula.
	oldPrice, oldQPU := operation_setting.Price, common.QuotaPerUnit
	t.Cleanup(func() { operation_setting.Price, common.QuotaPerUnit = oldPrice, oldQPU })
	common.QuotaPerUnit = 500000

	pbt.ForAll(t, "crypto_quote_monotonicity_and_precision", 150, func(r *rand.Rand) struct {
		Rate   float64
		Price  float64
		Coins1 int64
		Coins2 int64
	} {
		c1 := pbt.Int64Range(r, 1, 200)
		c2 := c1 + pbt.Int64Range(r, 0, 200)
		return struct {
			Rate   float64
			Price  float64
			Coins1 int64
			Coins2 int64
		}{
			Rate:   3.0 + r.Float64()*12.0,
			Price:  pbt.Pick(r, 0.5, 1.0, 2.0, 7.0, 7.3),
			Coins1: c1,
			Coins2: c2,
		}
	}, nil, func(tc struct {
		Rate   float64
		Price  float64
		Coins1 int64
		Coins2 int64
	}) error {
		operation_setting.Price = tc.Price
		now := time.Now()
		rateDec := decimal.NewFromFloat(tc.Rate).Round(4)
		cryptoRateMu.Lock()
		cryptoRateCache["usdt"] = cachedCryptoRate{rate: rateDec, at: now}
		delete(cryptoRateFailedAt, "usdt")
		cryptoRateMu.Unlock()
		cryptoRateNow = func() time.Time { return now }

		q1, err := quoteCryptoUsdTopup(context.Background(), tc.Coins1, "usdt.trc20", "default")
		if err != nil {
			return fmt.Errorf("quote1 failed: %v", err)
		}
		q2, err := quoteCryptoUsdTopup(context.Background(), tc.Coins2, "usdt.trc20", "default")
		if err != nil {
			return fmt.Errorf("quote2 failed: %v", err)
		}
		if q1.Coins != tc.Coins1 || q2.Coins != tc.Coins2 {
			return fmt.Errorf("coins mismatch: got %d/%d, want %d/%d", q1.Coins, q2.Coins, tc.Coins1, tc.Coins2)
		}
		if q1.CreditQuota <= 0 || q2.CreditQuota < q1.CreditQuota {
			return fmt.Errorf("monotonicity violated: coins %d->%d gave quota %d->%d (rate=%s price=%.2f)",
				tc.Coins1, tc.Coins2, q1.CreditQuota, q2.CreditQuota, rateDec, tc.Price)
		}
		if tc.Coins2 > tc.Coins1 && q2.CreditQuota <= q1.CreditQuota {
			return fmt.Errorf("strict monotonicity violated for %d < %d: %d vs %d",
				tc.Coins1, tc.Coins2, q1.CreditQuota, q2.CreditQuota)
		}
		return nil
	})
}

// ============================================================================
// 8. 2FA Lockout Status Endpoint & Expired Lockout Reset
// ============================================================================

func TestPBT_TwoFALockoutStatusAndExpiryReset(t *testing.T) {
	prevMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.TwoFABackupCode{}))
	model.DB = db
	t.Cleanup(func() {
		gin.SetMode(prevMode)
		model.DB = prevDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	type twoFACase struct {
		Seq          int
		Enabled      bool
		LockOffsetS  int // <0 expired, >0 active lock, 0 nil
		PrevFailures int
	}

	seq := 0
	pbt.ForAll(t, "twofa_status_and_expired_lockout_reset", 100, func(r *rand.Rand) twoFACase {
		seq++
		var offset int
		switch r.IntN(3) {
		case 0:
			offset = 0
		case 1:
			offset = -pbt.IntRange(r, 2, 3600)
		default:
			offset = pbt.IntRange(r, 30, 3600)
		}
		return twoFACase{
			Seq:          seq,
			Enabled:      pbt.Bool(r),
			LockOffsetS:  offset,
			PrevFailures: pbt.IntRange(r, common.MaxFailAttempts, common.MaxFailAttempts+10),
		}
	}, nil, func(tc twoFACase) error {
		userID := 1000 + tc.Seq
		var lockedUntil *time.Time
		if tc.LockOffsetS != 0 {
			ts := time.Now().Add(time.Duration(tc.LockOffsetS) * time.Second)
			lockedUntil = &ts
		}
		rec2fa := model.TwoFA{
			UserId:         userID,
			Secret:         "JBSWY3DPEHPK3PXP",
			IsEnabled:      tc.Enabled,
			FailedAttempts: tc.PrevFailures,
			LockedUntil:    lockedUntil,
		}
		if err := db.Create(&rec2fa).Error; err != nil {
			return err
		}

		// 1) Get2FAStatus must accurately report enabled & locked state.
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/user/2fa/status", nil)
		c.Set("id", userID)
		Get2FAStatus(c)
		if rec.Code != http.StatusOK {
			return fmt.Errorf("Get2FAStatus HTTP %d", rec.Code)
		}
		var body struct {
			Success bool `json:"success"`
			Data    struct {
				Enabled bool `json:"enabled"`
				Locked  bool `json:"locked"`
			} `json:"data"`
		}
		if err := common.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			return err
		}
		wantLocked := tc.LockOffsetS > 0
		if !body.Success || body.Data.Enabled != tc.Enabled || body.Data.Locked != wantLocked {
			return fmt.Errorf("Get2FAStatus got enabled=%v locked=%v, want %v/%v (offset=%d)",
				body.Data.Enabled, body.Data.Locked, tc.Enabled, wantLocked, tc.LockOffsetS)
		}

		// 2) For expired lockouts, the next failure MUST reset FailedAttempts to 1 and clear lock.
		if tc.LockOffsetS < 0 {
			if err := rec2fa.IncrementFailedAttempts(); err != nil {
				return err
			}
			if rec2fa.FailedAttempts != 1 {
				return fmt.Errorf("expired lockout failure count=%d, want 1", rec2fa.FailedAttempts)
			}
			if common.MaxFailAttempts > 1 && rec2fa.IsLocked() {
				return fmt.Errorf("expired lockout re-locked after single failure")
			}
		}
		return nil
	})
}
