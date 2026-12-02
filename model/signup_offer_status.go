package model

import (
	"github.com/QuantumNous/new-api/common"
)

const (
	SignupOfferAvailable = "available"
	SignupOfferFull      = "full"
	SignupOfferInactive  = "inactive"
	SignupOfferUnknown   = "unknown"
	signupOfferLimit     = 30
)

type signupOfferCampaignState struct {
	Enabled bool
	Claimed int64
}

// GetSignupOfferStatus reads the public signup offer state for an active
// referral owner. Unsupported databases and lookup failures are unknown.
func GetSignupOfferStatus(affCode string) string {
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || DB == nil {
		return SignupOfferUnknown
	}

	var campaign signupOfferCampaignState
	err := DB.Table(`public.users AS u`).
		Select(`c.enabled, c.claimed`).
		Joins(`JOIN pero_signup_offer.campaign AS c ON c.owner_id = u.id`).
		Where(`u.aff_code = ? AND u.deleted_at IS NULL`, affCode).
		Take(&campaign).Error
	if err != nil {
		return SignupOfferUnknown
	}
	return signupOfferStatus(campaign)
}

func signupOfferStatus(campaign signupOfferCampaignState) string {
	if !campaign.Enabled {
		return SignupOfferInactive
	}
	if campaign.Claimed >= signupOfferLimit {
		return SignupOfferFull
	}
	return SignupOfferAvailable
}
