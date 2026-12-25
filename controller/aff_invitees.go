package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func GetAffInvitees(c *gin.Context) {
	id := c.GetInt("id")
	page, _ := strconv.Atoi(c.Query("p"))
	limit, _ := strconv.Atoi(c.Query("page_size"))
	if limit < 1 {
		limit = 20
	}
	limit = min(limit, 100)
	// Bound the page before multiplying: the function takes an int32 offset.
	page = min(max(page, 1), 100_000)
	offset := (page - 1) * limit

	if common.MainDatabaseType() != common.DatabaseTypePostgreSQL {
		common.ApiSuccess(c, gin.H{
			"total":                  0,
			"offset":                 offset,
			"limit":                  limit,
			"share_rate":             nil,
			"month_start":            0,
			"month_commission_quota": nil,
			"total_commission_quota": nil,
			"items":                  []any{},
		})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	db := model.DB.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx)
	var text string
	err := db.Raw("select pero_affiliate.invitees(?, ?, ?)::text", id, offset, limit).Scan(&text).Error
	// Validate the object without decoding its quota values into float64.
	data := json.RawMessage(text)
	if err == nil && (common.GetJsonType(data) != "object" || common.Unmarshal(data, &struct{}{}) != nil) {
		err = errors.New("invalid invitees JSON object")
	}
	if err != nil {
		common.SysError(common.LogText("Failed to load invited users: user_id=%d err=%q", id, err))
		common.ApiErrorT(c, "Failed to load invited users")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": data})
}
