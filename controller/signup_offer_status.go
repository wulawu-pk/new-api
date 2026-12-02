package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const signupOfferUnknown = "unknown"

// GetSignupOfferStatus reports the public availability state for an active
// signup offer owner. It intentionally exposes no user or campaign details.
func GetSignupOfferStatus(c *gin.Context) {
	affCode := c.Query("aff")
	status := signupOfferUnknown
	if len(affCode) > 0 && len(affCode) <= 32 {
		status = model.GetSignupOfferStatus(affCode)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{"status": status},
	})
}
