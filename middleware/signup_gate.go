package middleware

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

var (
	signupTool     = regexp.MustCompile(`(?i)curl|wget|python|aiohttp|httpx|go-http|okhttp|java/|node-fetch|axios|undici|libwww|scrapy|postman|insomnia`)
	signupMajor    = regexp.MustCompile(`^([0-9]{1,4})(?:[.[:space:]]|$)`)
	signupLanguage = regexp.MustCompile(`^[a-zA-Z0-9-]{1,16}$`)
)

func signupProfile(c *gin.Context) string {
	ua := strings.TrimSpace(c.Request.UserAgent())
	if ua == "" || signupTool.MatchString(ua) {
		return "tool"
	}
	if c.GetHeader("Sec-Fetch-Mode") != "" || c.GetHeader("Sec-Ch-Ua") != "" {
		return ""
	}
	for _, brand := range []struct{ marker, name string }{{"Edg/", "edge/"}, {"Chromium/", "chromium/"}, {"Chrome/", "chrome/"}} {
		if _, version, found := strings.Cut(ua, brand.marker); found {
			if m := signupMajor.FindStringSubmatch(version); m != nil {
				return brand.name + m[1]
			}
			return ""
		}
	}
	return ""
}

func signupDecision(c *gin.Context, stage, profile, language, device, fp string) string {
	if model.DB == nil || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return "allow"
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 500*time.Millisecond)
	defer cancel()
	// Avoid GORM's interpolated traces and override pgx simple protocol for this query only.
	const query = "SELECT pero_gift_guard.signup_gate($1::text,$2::text,$3::text,$4::text,$5::text,$6::text)"
	var decision string
	err := model.DB.Statement.ConnPool.QueryRowContext(ctx, query, pgx.QueryExecModeExec, c.ClientIP(), stage, profile, language, device, fp).Scan(&decision)
	if err == nil && (decision == "allow" || decision == "deny" || decision == "challenge") {
		return decision
	}
	common.SysLog("signup_gate_unavailable")
	if signupProfile(c) != "" {
		return "deny"
	}
	return "allow"
}

const signupCheckKey = "signup.strict"
const signupProofKey = "signup.siteVerified"

func signupSite(host string) string {
	name, port, found := strings.Cut(host, ":")
	if found {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return ""
		}
	}
	switch strings.ToLower(name) {
	case "peroai.cc":
		return "peroai.cc"
	case "beta.peroai.cc":
		return "beta.peroai.cc"
	}
	return ""
}

func SignupGate(stage string) gin.HandlerFunc {
	return func(c *gin.Context) {
		lang, _, _ := strings.Cut(c.GetHeader("Accept-Language"), ",")
		lang = strings.TrimSpace(lang)
		if !signupLanguage.MatchString(lang) {
			lang = ""
		}
		decision := signupDecision(c, stage, signupProfile(c), strings.ToLower(lang), "", "")
		if decision == "deny" {
			c.AbortWithStatusJSON(200, gin.H{"success": false})
			return
		}
		c.Set(signupCheckKey, decision == "challenge")
		c.Next()
	}
}

// SignupDeviceAllowed reuses the site proof from this request. Turnstile
// tokens are single-use, so never submit the same token a second time.
func SignupDeviceAllowed(c *gin.Context, device, fp string) bool {
	decision := signupDecision(c, "device", "", "", device, fp)
	return decision == "allow" || (decision == "challenge" && c.GetBool(signupProofKey))
}
