package model

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/pbt"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// 1. Log Metadata Role Isolation & Sanitization
//    (commits 6843a0de, 61279c16, bf62b893, 02adca56, 8e1224ae, beb6191a)
// ============================================================================

func TestPBT_FormatLogOtherAndUserLogIsolation(t *testing.T) {
	forbiddenForUser := []string{
		"admin_info", "root_info", "audit_info",
		"channel_id", "channel_name", "channel_type",
		"reject_reason", "violation_fee_marker",
		"upstream_error_type", "upstream_error_code",
		"expr_b64", "request_rules", "response_model",
	}

	pbt.ForAll(t, "log_other_user_role_isolation", 300, func(r *rand.Rand) map[string]any {
		m := map[string]any{
			"request_path": "/v1/chat/completions",
			"model_price":  0.5,
			"credits":      0.01234,
			"large_int":    int64(9007199254740993),
			"admin_info": map[string]any{
				"upstream_error": "supergpt account pool exhausted " + pbt.AlphaNum(r, 4, 10),
				"response_model": map[string]any{"requested_model": "a", "returned_model": "b"},
				"expr_b64":       "dGllcigp",
				"user_agent":     "curl/8.0",
			},
			"root_info":  map[string]any{"upstream_request_id": "req_" + pbt.AlphaNum(r, 8, 16)},
			"audit_info": map[string]any{"method": "POST"},
			"stream_status": map[string]any{
				"status":          "completed",
				"end_reason":      "done",
				"upstream_secret": "leak_" + pbt.AlphaNum(r, 4, 8),
				"internal_error":  "supergpt 502",
			},
		}
		// Randomly inject subset of legacy sensitive & pricing keys
		for _, k := range forbiddenForUser {
			if pbt.Bool(r) {
				m[k] = "secret_" + pbt.AlphaNum(r, 3, 10)
			}
		}
		if pbt.Bool(r) {
			m["violation_fee"] = true
			m["base_amount"] = 100
			m["group_ratio"] = 0.5
			m["violation_fee_code"] = "vf_internal"
		}
		return m
	}, nil, func(m map[string]any) error {
		rawBytes, err := json.Marshal(m)
		if err != nil {
			return err
		}
		raw := string(rawBytes)
		logEntry := &Log{
			Id:          999,
			ChannelId:   42,
			ChannelName: "supergpt-secret-channel",
			Other:       raw,
		}
		formatUserLogs([]*Log{logEntry}, 0)

		if logEntry.ChannelId != 0 || logEntry.ChannelName != "" {
			return fmt.Errorf("channel leaked on user log: id=%d name=%q", logEntry.ChannelId, logEntry.ChannelName)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(logEntry.Other), &parsed); err != nil {
			return fmt.Errorf("formatted user Other is invalid JSON: %v", err)
		}
		for _, k := range forbiddenForUser {
			if _, exists := parsed[k]; exists {
				return fmt.Errorf("forbidden key %q leaked to user: %s", k, logEntry.Other)
			}
		}
		if _, hasVF := m["violation_fee"]; hasVF {
			for _, vfKey := range []string{"base_amount", "group_ratio", "violation_fee_code"} {
				if _, exists := parsed[vfKey]; exists {
					return fmt.Errorf("violation_fee internal key %q leaked: %s", vfKey, logEntry.Other)
				}
			}
		}
		if ss, ok := parsed["stream_status"].(map[string]any); ok {
			if _, leak1 := ss["upstream_secret"]; leak1 {
				return fmt.Errorf("stream_status leaked upstream_secret")
			}
			if _, leak2 := ss["internal_error"]; leak2 {
				return fmt.Errorf("stream_status leaked internal_error")
			}
		}
		// Preserve >2^53 integer verbatim
		if !strings.Contains(logEntry.Other, "9007199254740993") {
			return fmt.Errorf("large int precision lost: %s", logEntry.Other)
		}
		// Idempotent
		again := formatLogOtherJSON(logEntry.Other, logOtherVisibilityUser)
		if again != logEntry.Other {
			return fmt.Errorf("formatLogOtherJSON(user) not idempotent")
		}
		// Admin view must still strip root_info
		adminFormatted := formatLogOtherJSON(raw, logOtherVisibilityAdmin)
		var adminParsed map[string]any
		if err := json.Unmarshal([]byte(adminFormatted), &adminParsed); err != nil {
			return err
		}
		if _, hasRoot := adminParsed["root_info"]; hasRoot {
			return fmt.Errorf("admin view leaked root_info")
		}
		return nil
	})

	// LogOther.SetPublic must reject all reserved/sensitive keys
	pbt.ForAll(t, "log_other_set_public_rejects_reserved", 200, func(r *rand.Rand) string {
		all := append([]string{logOtherAdminInfoKey, logOtherRootInfoKey, logOtherAuditInfoKey}, legacySensitiveLogOtherKeys...)
		return pbt.Pick(r, all...)
	}, nil, func(key string) error {
		lo := NewLogOther()
		if lo.SetPublic(key, "val") {
			return fmt.Errorf("SetPublic accepted reserved key %q", key)
		}
		return nil
	})
}

// ============================================================================
// 2. Stale Epay Order Expiration & Late Payment State Machine
//    (commits b63e5567, 1aeae294)
// ============================================================================

func TestPBT_ExpireStaleEpayTopUpsAndLatePayment(t *testing.T) {
	// Property A: ExpireStaleEpayTopUps transitions ONLY epay + pending + 0 < create_time < cutoff
	pbt.ForAll(t, "expire_stale_epay_boundary", 60, func(r *rand.Rand) struct {
		Cutoff int64
		Orders []TopUp
	} {
		cutoff := pbt.Int64Range(r, 1000, 100000)
		n := pbt.IntRange(r, 1, 12)
		orders := make([]TopUp, n)
		for i := 0; i < n; i++ {
			provider := pbt.Pick(r, PaymentProviderEpay, PaymentProviderStripe, PaymentProviderCreem)
			status := pbt.Pick(r, common.TopUpStatusPending, common.TopUpStatusSuccess, common.TopUpStatusExpired, "failed")
			var createTime int64
			switch r.IntN(5) {
			case 0:
				createTime = 0
			case 1:
				createTime = cutoff - 1
			case 2:
				createTime = cutoff
			case 3:
				createTime = cutoff + 1
			default:
				createTime = pbt.Int64Range(r, 1, cutoff*2)
			}
			orders[i] = TopUp{
				UserId:          701,
				TradeNo:         fmt.Sprintf("pbt-exp-%d-%d", cutoff, i),
				PaymentProvider: provider,
				PaymentMethod:   "usdt.trc20",
				Status:          status,
				CreateTime:      createTime,
				Money:           10,
				Amount:          2,
				CreditQuota:     500000,
			}
		}
		return struct {
			Cutoff int64
			Orders []TopUp
		}{Cutoff: cutoff, Orders: orders}
	}, nil, func(tc struct {
		Cutoff int64
		Orders []TopUp
	}) error {
		DB.Exec("DELETE FROM top_ups")
		wantExpired := 0
		for i := range tc.Orders {
			if err := tc.Orders[i].Insert(); err != nil {
				return err
			}
			if tc.Orders[i].PaymentProvider == PaymentProviderEpay &&
				tc.Orders[i].Status == common.TopUpStatusPending &&
				tc.Orders[i].CreateTime > 0 &&
				tc.Orders[i].CreateTime < tc.Cutoff {
				wantExpired++
			}
		}
		got, err := ExpireStaleEpayTopUps(tc.Cutoff)
		if err != nil {
			return err
		}
		if int(got) != wantExpired {
			return fmt.Errorf("expired count=%d, want %d (cutoff=%d)", got, wantExpired, tc.Cutoff)
		}
		for _, o := range tc.Orders {
			stored := GetTopUpByTradeNo(o.TradeNo)
			if stored == nil {
				return fmt.Errorf("order %s disappeared", o.TradeNo)
			}
			shouldExpire := o.PaymentProvider == PaymentProviderEpay &&
				o.Status == common.TopUpStatusPending &&
				o.CreateTime > 0 &&
				o.CreateTime < tc.Cutoff
			wantStatus := o.Status
			if shouldExpire {
				wantStatus = common.TopUpStatusExpired
			}
			if stored.Status != wantStatus {
				return fmt.Errorf("order %s (provider=%s status=%s ct=%d cutoff=%d): got %s want %s",
					o.TradeNo, o.PaymentProvider, o.Status, o.CreateTime, tc.Cutoff, stored.Status, wantStatus)
			}
		}
		// Idempotent second pass
		got2, err := ExpireStaleEpayTopUps(tc.Cutoff)
		if err != nil {
			return err
		}
		if got2 != 0 {
			return fmt.Errorf("second ExpireStaleEpayTopUps affected %d rows, want 0", got2)
		}
		return nil
	})

	// Property B: epayMoneyMatches decimal equivalence & mismatch rejection
	pbt.ForAll(t, "epay_money_decimal_matching", 300, func(r *rand.Rand) struct {
		Coins       int64
		CreditQuota int64
		DeltaCents  int
	} {
		return struct {
			Coins       int64
			CreditQuota int64
			DeltaCents  int
		}{
			Coins:       pbt.Int64Range(r, 1, 10000),
			CreditQuota: pbt.Pick(r, int64(0), int64(3335000)),
			DeltaCents:  pbt.Pick(r, 0, 0, -1, 1, 10, -50),
		}
	}, nil, func(tc struct {
		Coins       int64
		CreditQuota int64
		DeltaCents  int
	}) error {
		topUp := &TopUp{Money: float64(tc.Coins), CreditQuota: tc.CreditQuota}
		// Exact match with different decimal formatting ("10", "10.0", "10.00")
		for _, fmtStr := range []string{
			fmt.Sprintf("%d", tc.Coins),
			fmt.Sprintf("%d.0", tc.Coins),
			fmt.Sprintf("%d.00", tc.Coins),
		} {
			if _, ok := topUp.epayMoneyMatches(fmtStr); !ok {
				return fmt.Errorf("expected %s to match %.2f", fmtStr, topUp.Money)
			}
		}
		// Non-matching amount must fail
		if tc.DeltaCents != 0 {
			wrong := fmt.Sprintf("%.2f", float64(tc.Coins)+float64(tc.DeltaCents)/100.0)
			if _, ok := topUp.epayMoneyMatches(wrong); ok {
				return fmt.Errorf("mismatched callback %s matched %.2f", wrong, topUp.Money)
			}
		}
		// Non-numeric garbage must fail
		if _, ok := topUp.epayMoneyMatches("not-a-number"); ok {
			return fmt.Errorf("garbage string matched")
		}
		return nil
	})

	// Property C: Late payment recovery on expired epay order credits quota exactly once
	pbt.ForAll(t, "epay_late_payment_idempotent_credit", 40, func(r *rand.Rand) struct {
		InitialQuota int
		CreditQuota  int64
		Money        int64
		Status       string
	} {
		return struct {
			InitialQuota int
			CreditQuota  int64
			Money        int64
			Status       string
		}{
			InitialQuota: pbt.IntRange(r, 0, 100000),
			CreditQuota:  pbt.Int64Range(r, 500, 5000000),
			Money:        pbt.Int64Range(r, 1, 500),
			Status:       pbt.Pick(r, common.TopUpStatusPending, common.TopUpStatusExpired),
		}
	}, nil, func(tc struct {
		InitialQuota int
		CreditQuota  int64
		Money        int64
		Status       string
	}) error {
		DB.Exec("DELETE FROM top_ups")
		DB.Exec("DELETE FROM users")
		DB.Exec("DELETE FROM logs")
		user := &User{Id: 702, Username: "pbt_late_pay", Status: common.UserStatusEnabled, Quota: tc.InitialQuota}
		if err := DB.Create(user).Error; err != nil {
			return err
		}
		order := &TopUp{
			UserId: user.Id, TradeNo: "pbt-late", PaymentProvider: PaymentProviderEpay,
			PaymentMethod: "usdt.trc20", Status: tc.Status, CreateTime: 100,
			Money: float64(tc.Money), Amount: tc.Money, CreditQuota: tc.CreditQuota,
		}
		if err := order.Insert(); err != nil {
			return err
		}
		// Wrong money must fail and credit nothing
		if _, err := RechargeEpay(order.TradeNo, "usdt.bep20", fmt.Sprintf("%d.01", tc.Money), "127.0.0.1"); err == nil {
			return fmt.Errorf("wrong money succeeded")
		}
		var u User
		if err := DB.First(&u, user.Id).Error; err != nil {
			return err
		}
		if u.Quota != tc.InitialQuota {
			return fmt.Errorf("quota changed after rejected callback: got %d want %d", u.Quota, tc.InitialQuota)
		}
		// First valid callback credits exact CreditQuota
		done, err := RechargeEpay(order.TradeNo, "usdt.bep20", fmt.Sprintf("%d.00", tc.Money), "127.0.0.1")
		if err != nil || done {
			return fmt.Errorf("first valid callback failed: done=%v err=%v", done, err)
		}
		// Duplicate callback must be idempotent and NOT double-credit
		done2, err := RechargeEpay(order.TradeNo, "usdt.bep20", fmt.Sprintf("%d", tc.Money), "127.0.0.1")
		if err != nil || !done2 {
			return fmt.Errorf("duplicate callback unexpected: done=%v err=%v", done2, err)
		}
		if err := DB.First(&u, user.Id).Error; err != nil {
			return err
		}
		wantQuota := tc.InitialQuota + int(tc.CreditQuota)
		if u.Quota != wantQuota {
			return fmt.Errorf("final quota=%d want %d", u.Quota, wantQuota)
		}
		// PaymentMethod kept original, ActualPaymentMethod recorded different chain
		stored := GetTopUpByTradeNo(order.TradeNo)
		if stored.PaymentMethod != "usdt.trc20" || stored.ActualPaymentMethod != "usdt.bep20" {
			return fmt.Errorf("payment methods wrong: method=%s actual=%s", stored.PaymentMethod, stored.ActualPaymentMethod)
		}
		return nil
	})
}

// ============================================================================
// 3. Redis Auth Cache Integrity MAC (commit 54f017b4)
// ============================================================================

func TestPBT_AuthCacheIntegrityMAC(t *testing.T) {
	prevSecret := common.CryptoSecret
	common.CryptoSecret = "pbt-auth-cache-secret"
	t.Cleanup(func() { common.CryptoSecret = prevSecret })

	pbt.ForAll(t, "auth_cache_mac_tamper_detection", 300, func(r *rand.Rand) struct {
		Key         string
		Role        int
		AuthVersion int
		Group       string
	} {
		return struct {
			Key         string
			Role        int
			AuthVersion int
			Group       string
		}{
			Key:         "user:" + pbt.AlphaNum(r, 1, 16),
			Role:        pbt.Pick(r, common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser),
			AuthVersion: pbt.IntRange(r, 1, 1000),
			Group:       pbt.Pick(r, "default", "gpt-pro", "claude-kiro", pbt.AlphaNum(r, 1, 8)),
		}
	}, nil, func(tc struct {
		Key         string
		Role        int
		AuthVersion int
		Group       string
	}) error {
		meta := map[string]any{"role": tc.Role, "auth_version": tc.AuthVersion, "group": tc.Group}
		mac, err := authCacheMAC(tc.Key, meta)
		if err != nil {
			return err
		}
		future := time.Now().Add(time.Minute).UnixMilli()
		past := time.Now().Add(-time.Second).UnixMilli()
		if !validAuthCacheMAC(mac, mac, future) {
			return fmt.Errorf("valid MAC rejected")
		}
		// Expired timestamp MUST fail
		if validAuthCacheMAC(mac, mac, past) {
			return fmt.Errorf("expired MAC accepted")
		}
		// Tampered role MUST produce different MAC and fail verification
		tamperedMeta := map[string]any{"role": tc.Role + 1, "auth_version": tc.AuthVersion, "group": tc.Group}
		tamperedMAC, err := authCacheMAC(tc.Key, tamperedMeta)
		if err != nil {
			return err
		}
		if validAuthCacheMAC(tamperedMAC, mac, future) {
			return fmt.Errorf("tampered metadata accepted with old MAC")
		}
		// Different key MUST NOT reuse MAC (cross-key replay)
		otherKeyMAC, err := authCacheMAC(tc.Key+"_other", meta)
		if err != nil {
			return err
		}
		if validAuthCacheMAC(otherKeyMAC, mac, future) {
			return fmt.Errorf("cross-key replay accepted")
		}
		return nil
	})
}

// ============================================================================
// 4. 2FA Lockout Expiry Resets Failure Counter (commit d0d058fb)
// ============================================================================

func TestPBT_TwoFALockoutExpiryRestartsFailureCount(t *testing.T) {
	pbt.ForAll(t, "twofa_lockout_expiry_reset", 50, func(r *rand.Rand) struct {
		PrevFailures int
		PastSeconds  int
	} {
		return struct {
			PrevFailures int
			PastSeconds  int
		}{
			PrevFailures: pbt.IntRange(r, common.MaxFailAttempts, common.MaxFailAttempts+20),
			PastSeconds:  pbt.IntRange(r, 1, 3600),
		}
	}, nil, func(tc struct {
		PrevFailures int
		PastSeconds  int
	}) error {
		DB.Exec("DELETE FROM two_fas")
		expiredAt := time.Now().Add(-time.Duration(tc.PastSeconds) * time.Second)
		rec := TwoFA{
			UserId:         801,
			Secret:         "JBSWY3DPEHPK3PXP",
			IsEnabled:      true,
			FailedAttempts: tc.PrevFailures,
			LockedUntil:    &expiredAt,
		}
		if err := DB.Create(&rec).Error; err != nil {
			return err
		}
		if rec.IsLocked() {
			return fmt.Errorf("expired lockout reported as locked")
		}
		if err := rec.IncrementFailedAttempts(); err != nil {
			return err
		}
		if rec.FailedAttempts != 1 {
			return fmt.Errorf("after expired lockout, FailedAttempts=%d, want 1 (prev=%d)", rec.FailedAttempts, tc.PrevFailures)
		}
		if common.MaxFailAttempts > 1 && rec.LockedUntil != nil {
			return fmt.Errorf("after first failure in new window, should not be immediately re-locked")
		}
		return nil
	})
}

// ============================================================================
// 5. Channel Status CAS Preserves Manual Disable (commits b66595b4, 24085fa6)
// ============================================================================

func TestPBT_ChannelStatusCASPreservesManualDisable(t *testing.T) {
	prevMem := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = prevMem })

	pbt.ForAll(t, "channel_status_cas_preserves_manual_disable", 40, func(r *rand.Rand) struct {
		UsedDelta int64
		NewModels string
	} {
		return struct {
			UsedDelta int64
			NewModels string
		}{
			UsedDelta: pbt.Int64Range(r, 1, 100000),
			NewModels: "model-" + pbt.AlphaNum(r, 3, 8),
		}
	}, nil, func(tc struct {
		UsedDelta int64
		NewModels string
	}) error {
		DB.Exec("DELETE FROM abilities")
		DB.Exec("DELETE FROM channels")
		ch := Channel{
			Name: "pbt-ch", Key: "k1", Status: common.ChannelStatusEnabled,
			Models: "m0", Group: "gpt-pro", UsedQuota: 10,
		}
		if err := DB.Create(&ch).Error; err != nil {
			return err
		}
		// Stale reader reads enabled channel before admin manually disables it.
		stale, err := GetChannelById(ch.Id, true)
		if err != nil {
			return err
		}
		// Admin manually disables channel & updates unowned columns.
		if err := DB.Model(&Channel{}).Where("id = ?", ch.Id).Updates(map[string]any{
			"status":     common.ChannelStatusManuallyDisabled,
			"used_quota": 10 + tc.UsedDelta,
			"models":     tc.NewModels,
		}).Error; err != nil {
			return err
		}
		// Request failure tries CAS auto-disable expecting Enabled: MUST NOT overwrite manual disable!
		stale.Status = common.ChannelStatusAutoDisabled
		saved, err := stale.saveStatusState(DB, common.ChannelStatusEnabled)
		if err != nil {
			return err
		}
		if saved {
			return fmt.Errorf("auto-disable CAS succeeded over manually disabled channel")
		}
		var stored Channel
		if err := DB.First(&stored, ch.Id).Error; err != nil {
			return err
		}
		if stored.Status != common.ChannelStatusManuallyDisabled {
			return fmt.Errorf("manual disable overwritten to %d", stored.Status)
		}
		if stored.UsedQuota != 10+tc.UsedDelta || stored.Models != tc.NewModels {
			return fmt.Errorf("unowned columns clobbered: quota=%d models=%s", stored.UsedQuota, stored.Models)
		}
		return nil
	})
}

// ============================================================================
// 6. Signup Offer Status Pure State Machine (commit c15bf011)
// ============================================================================

func TestPBT_SignupOfferStatusTransitions(t *testing.T) {
	pbt.ForAll(t, "signup_offer_status_state_machine", 300, func(r *rand.Rand) signupOfferCampaignState {
		claimed := pbt.Pick(r, int64(math.MinInt64), int64(-1), int64(0), int64(29), int64(30), int64(31), int64(math.MaxInt64), pbt.Int64Range(r, 0, 100))
		return signupOfferCampaignState{
			Enabled: pbt.Bool(r),
			Claimed: claimed,
		}
	}, nil, func(c signupOfferCampaignState) error {
		got := signupOfferStatus(c)
		switch {
		case !c.Enabled && got != SignupOfferInactive:
			return fmt.Errorf("disabled campaign returned %q, want %q", got, SignupOfferInactive)
		case c.Enabled && c.Claimed >= signupOfferLimit && got != SignupOfferFull:
			return fmt.Errorf("claimed=%d >= %d returned %q, want %q", c.Claimed, signupOfferLimit, got, SignupOfferFull)
		case c.Enabled && c.Claimed < signupOfferLimit && got != SignupOfferAvailable:
			return fmt.Errorf("claimed=%d < %d returned %q, want %q", c.Claimed, signupOfferLimit, got, SignupOfferAvailable)
		}
		require.Contains(t, []string{SignupOfferAvailable, SignupOfferFull, SignupOfferInactive}, got)
		return nil
	})
}
