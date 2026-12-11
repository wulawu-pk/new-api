package i18n

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisposableEmailTranslations(t *testing.T) {
	require.NoError(t, Init())
	const message = "Temporary email addresses are not supported. Please use a regular email address."
	assert.Equal(t, message, Translate(LangEn, MsgAccountEmailDisposable))
	assert.Equal(t, "暂不支持临时邮箱，请换用常用邮箱。", Translate(LangZhCN, MsgAccountEmailDisposable))
	assert.Equal(t, "暫不支援臨時信箱，請改用常用信箱。", Translate(LangZhTW, MsgAccountEmailDisposable))
}
