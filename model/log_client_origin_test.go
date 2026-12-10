package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Client IP, country and the missing-User-Agent marker are admin diagnostics:
// the owner's own log API must not return them, admins must.
func TestClientOriginStaysAdminOnly(t *testing.T) {
	other := NewLogOther()
	other.SetPublic("request_path", "/v1/responses")
	other.SetAdmin("client_ip", "203.0.113.9")
	other.SetAdmin("client_country", "CN")
	other.SetAdmin("no_user_agent", true)
	raw := other.JSONString()

	user := &Log{Other: raw}
	formatUserLog(user)
	assert.Contains(t, user.Other, "request_path")
	for _, secret := range []string{"client_ip", "203.0.113.9", "client_country", "no_user_agent", "admin_info"} {
		assert.NotContains(t, user.Other, secret)
	}

	admin := []*Log{{Other: raw}}
	FormatAdminLogs(admin)
	require.Contains(t, admin[0].Other, "admin_info")
	for _, want := range []string{`"client_ip":"203.0.113.9"`, `"client_country":"CN"`, `"no_user_agent":true`} {
		assert.Contains(t, admin[0].Other, want)
	}
}
