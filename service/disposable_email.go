package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var disposableEmailChecker = checkDisposableEmail

func checkDisposableEmail(email string) (bool, error) {
	if common.MainDatabaseType() != common.DatabaseTypePostgreSQL {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// GORM's SQL logger can interpolate the full address on query failure.
	// The caller logs the domain alone when this optional lookup is unavailable.
	db := model.DB.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx)
	var disposable bool
	err := db.Raw("select pero_gift_guard.is_disposable(?)", email).Scan(&disposable).Error
	return disposable, err
}
