package middleware

import (
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

type turnstileCheckResponse struct {
	Success  bool `json:"success"`
	Hostname any  `json:"hostname"`
}

func TurnstileCheck() gin.HandlerFunc {
	return func(c *gin.Context) {
		_, signup := c.Get(signupCheckKey)
		strict := c.GetBool(signupCheckKey)
		if common.TurnstileCheckEnabled {
			response := c.Query("turnstile")
			if response == "" {
				common.ApiErrorT(c, "Turnstile token is empty")
				c.Abort()
				return
			}
			rawRes, err := http.PostForm("https://challenges.cloudflare.com/turnstile/v0/siteverify", url.Values{
				"secret":   {common.TurnstileSecretKey},
				"response": {response},
				"remoteip": {c.ClientIP()},
			})
			var res turnstileCheckResponse
			if err == nil {
				defer rawRes.Body.Close()
				err = common.DecodeJson(rawRes.Body, &res)
			}
			if err != nil {
				if signup {
					common.SysLog("signup_turnstile_unavailable")
					c.AbortWithStatusJSON(http.StatusOK, gin.H{"success": false})
					return
				}
				common.SysLog(err.Error())
				c.JSON(http.StatusOK, gin.H{
					"success": false,
					"message": err.Error(),
				})
				c.Abort()
				return
			}
			if signup && res.Success && rawRes.StatusCode == http.StatusOK {
				hostname, _ := res.Hostname.(string)
				site := signupSite(hostname)
				c.Set(signupProofKey, site != "" && site == signupSite(c.Request.Host))
			}
			if !res.Success {
				common.ApiErrorT(c, "Turnstile verification failed, please refresh and try again!")
				c.Abort()
				return
			}
		}
		if strict && !c.GetBool(signupProofKey) {
			c.AbortWithStatusJSON(http.StatusOK, gin.H{"success": false})
			return
		}
		c.Next()
	}
}
