package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func GetRankings(c *gin.Context) {
	c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "rankings is disabled"})
}
