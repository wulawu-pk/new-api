package controller

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedemptionKeyLogValueMasksMiddle(t *testing.T) {
	key := "redemption-secret-credential"
	logged := maskRedemptionKey(key)

	require.NotContains(t, logged, key)
	require.True(t, strings.HasPrefix(logged, key[:4]))
	require.True(t, strings.HasSuffix(logged, key[len(key)-4:]))
}

func TestRedemptionKeyLogValueHidesShortKeys(t *testing.T) {
	require.Equal(t, "[masked]", maskRedemptionKey("12345678"))
	for _, key := range []string{"abc", "1234"} {
		require.NotContains(t, maskRedemptionKey(key), key)
	}
	require.Equal(t, "[masked]", maskRedemptionKey(""))
}
