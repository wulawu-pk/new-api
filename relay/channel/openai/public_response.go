package openai

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Remove known gateway metadata at the protocol envelope only. Tool arguments,
// transcripts and other user-controlled objects may legitimately use these names.
func publicEnvelope(payload []byte) []byte {
	root := gjson.ParseBytes(payload)
	if !root.IsObject() {
		return payload
	}
	root.ForEach(func(key, _ gjson.Result) bool {
		switch key.String() {
		case "provider", "provider_name", "provider_usage", "billing_usage", "upstream_id", "upstream_model", "cost", "credits":
			payload, _ = sjson.DeleteBytes(payload, key.String())
		}
		return true
	})
	return payload
}
