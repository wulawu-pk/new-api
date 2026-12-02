package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSignupOfferStatusClassifiesCampaignState(t *testing.T) {
	tests := []struct {
		name     string
		campaign signupOfferCampaignState
		want     string
	}{
		{name: "active offer has capacity", campaign: signupOfferCampaignState{Enabled: true, Claimed: 29}, want: SignupOfferAvailable},
		{name: "active offer at limit is full", campaign: signupOfferCampaignState{Enabled: true, Claimed: 30}, want: SignupOfferFull},
		{name: "disabled offer is inactive", campaign: signupOfferCampaignState{Enabled: false, Claimed: 30}, want: SignupOfferInactive},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, signupOfferStatus(test.campaign))
		})
	}
}
