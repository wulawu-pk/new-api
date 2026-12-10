package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The sign-up page sends a device id and a fingerprint hash; only well-formed
// hex tokens reach the gift guard, so junk cannot poison or bypass it.
func TestSignupDeviceTokenAcceptsOnlyHex(t *testing.T) {
	good := strings.Repeat("ab12", 8) // 32 hex
	cases := map[string]string{
		good:                         good,
		"  " + strings.ToUpper(good): good,
		strings.Repeat("a", 16):      strings.Repeat("a", 16),
		strings.Repeat("a", 64):      strings.Repeat("a", 64),
		strings.Repeat("a", 15):      "",
		strings.Repeat("a", 65):      "",
		"":                           "",
		"zz" + good[2:]:              "",
		"'; drop table users; --":    "",
	}
	for in, want := range cases {
		assert.Equal(t, want, SignupDeviceToken(in), in)
	}
}

func TestDeviceFieldsAreNotPersisted(t *testing.T) {
	setupUserUpdateTestState(t)
	user := &User{Username: "devtest", Password: "devtest-pass", DeviceId: strings.Repeat("a", 32), DeviceFingerprint: strings.Repeat("b", 64)}
	assert.NoError(t, user.Insert(0))
	cols, err := DB.Migrator().ColumnTypes(&User{})
	assert.NoError(t, err)
	for _, c := range cols {
		name := strings.ToLower(c.Name())
		assert.NotContains(t, name, "device")
		assert.NotContains(t, name, "fingerprint")
	}
}
