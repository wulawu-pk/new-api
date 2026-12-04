package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// StartTopUpExpireTask marks unpaid epay orders expired when the gateway
// does not send a cancellation callback. Only the master runs the sweep.
func StartTopUpExpireTask() {
	if !common.IsMasterNode {
		return
	}
	minutes := common.GetEnvOrDefault("TOPUP_PENDING_EXPIRE_MINUTES", 120)
	if minutes <= 0 {
		return
	}
	minutes = max(minutes, 60) // Never undercut the gateway's longest payment timeout.
	go func() {
		expireStaleEpayTopUps(minutes)
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			expireStaleEpayTopUps(minutes)
		}
	}()
}

func expireStaleEpayTopUps(minutes int) {
	now := time.Now().Unix()
	if int64(minutes) > now/60 {
		return // No positive creation time qualifies; avoid overflowing the conversion.
	}
	count, err := model.ExpireStaleEpayTopUps(now - int64(minutes)*60)
	if err != nil {
		common.SysError(common.LogText("failed to expire stale epay top-up orders: %s", err.Error()))
	} else if count > 0 {
		common.SysLog(common.LogText("expired %d stale epay top-up orders older than %d minutes", count, minutes))
	}
}
