package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoRequestRewritesOnlyWhenOptedInOnClaudeChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	input := ` { "messages" : [{"content":[{"type":"tool_use","id":"call_x"}]}] } `
	for _, test := range []struct {
		name        string
		channelType int
		enabled     bool
		want        string
	}{
		{name: "enabled Claude", channelType: constant.ChannelTypeAnthropic, enabled: true, want: `toolu_x`},
		{name: "disabled Claude", channelType: constant.ChannelTypeAnthropic, want: input},
		{name: "enabled non-Claude", channelType: constant.ChannelTypeOpenAI, enabled: true, want: input},
	} {
		t.Run(test.name, func(t *testing.T) {
			var received string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				received = string(body)
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(""))
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:          test.channelType,
					ChannelBaseUrl:       upstream.URL,
					ChannelOtherSettings: dto.ChannelOtherSettings{ClaudeToolIDRewrite: test.enabled},
				},
			}
			resp, err := (&Adaptor{}).DoRequest(c, info, strings.NewReader(input))
			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.NoError(t, resp.(*http.Response).Body.Close())
			if test.enabled && test.channelType == constant.ChannelTypeAnthropic {
				assert.Contains(t, received, test.want)
			} else {
				assert.Equal(t, test.want, received)
			}
		})
	}
}
