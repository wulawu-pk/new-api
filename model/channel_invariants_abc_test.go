package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvariantC3_AutoRecoveryReEnablesManuallyDisabledChannel reproduces Z3 counterexample C3:
// Suppose a channel is AutoDisabled (3) and a background health-check reads `channel.Status == 3`
// before starting the upstream test (controller/channel-test.go:963). While the test is in flight,
// an administrator manually disables the channel (`UpdateChannelStatusManual(..., ManuallyDisabled)`).
// When the in-flight test succeeds, `ShouldEnableChannel(nil, staleSnapshot.Status)` returns true
// and calls `service.EnableChannel` -> `UpdateChannelStatus(id, "", ChannelStatusEnabled, "")`.
// Because `tryUpdateChannelStatus` (model/channel.go:816, 830) ONLY guards
// `status == ChannelStatusAutoDisabled` against `ChannelStatusManuallyDisabled`, it re-reads
// `previousStatus = ManuallyDisabled` from DB and CAS-updates `2 -> 1`, re-enabling the channel!
func TestInvariantC3_AutoRecoveryReEnablesManuallyDisabledChannel(t *testing.T) {
	setupChannelStatusTest(t)

	channel := Channel{
		Name:   "manual-disable-vs-autorecovery-c3",
		Key:    "sk-test-c3",
		Status: common.ChannelStatusAutoDisabled,
		Models: "gpt-4o",
		Group:  "vip",
	}
	require.NoError(t, DB.Create(&channel).Error)
	require.NoError(t, DB.Create(&Ability{
		Group:     "vip",
		Model:     "gpt-4o",
		ChannelId: channel.Id,
		Enabled:   false,
	}).Error)

	// Step 1: Health-check worker snapshots channel while it is AutoDisabled (3).
	staleSnapshot, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	require.Equal(t, common.ChannelStatusAutoDisabled, staleSnapshot.Status)

	// Step 2: Admin manually disables the channel while the health-check is in flight.
	manualOK := UpdateChannelStatusManual(channel.Id, "", common.ChannelStatusManuallyDisabled, "admin manual disable")
	require.True(t, manualOK)

	var afterAdmin Channel
	require.NoError(t, DB.First(&afterAdmin, channel.Id).Error)
	require.Equal(t, common.ChannelStatusManuallyDisabled, afterAdmin.Status)

	// Step 3: In-flight health-check succeeds and triggers automatic recovery via UpdateChannelStatus(..., Enabled).
	// (Matches controller/channel-test.go:963-964 -> service/channel.go:51.)
	autoEnableChanged := UpdateChannelStatus(channel.Id, "", common.ChannelStatusEnabled, "")

	var finalChannel Channel
	require.NoError(t, DB.First(&finalChannel, channel.Id).Error)
	var finalAbility Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&finalAbility).Error)

	// Confirmed defect: automatic recovery silently overwrote ManuallyDisabled (2) -> Enabled (1) and re-enabled abilities!
	assert.True(t, autoEnableChanged, "expected UpdateChannelStatus(Enabled) to succeed reproducing C3")
	assert.Equal(t, common.ChannelStatusEnabled, finalChannel.Status, "expected manually disabled channel to be re-enabled reproducing C3")
	assert.True(t, finalAbility.Enabled, "expected ability row to be re-enabled reproducing C3")
	t.Logf("[C3 CONFIRMED] Admin set status=%d (ManuallyDisabled), then automatic UpdateChannelStatus(Enabled) returned changed=%v -> DB status=%d (Enabled), ability.enabled=%v",
		afterAdmin.Status, autoEnableChanged, finalChannel.Status, finalAbility.Enabled)
}
