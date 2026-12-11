package helper

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// PublicResponseModel rewrites protocol metadata after upstream usage and model observation.
func PublicResponseModel(payload []byte, path, requested string) []byte {
	if requested == "" || !gjson.GetBytes(payload, path).Exists() {
		return payload
	}
	updated, _ := sjson.SetBytes(payload, path, requested)
	return updated
}
