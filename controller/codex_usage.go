package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func GetCodexChannelUsage(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "codex channel is not enabled"})
}

func GetCodexChannelRateLimitResetCredits(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "codex channel is not enabled"})
}

func ResetCodexChannelUsage(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "codex channel is not enabled"})
}
