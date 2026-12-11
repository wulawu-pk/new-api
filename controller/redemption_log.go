package controller

func maskRedemptionKey(key string) string {
	if len(key) <= 8 {
		return "[masked]"
	}
	return key[:4] + "****" + key[len(key)-4:]
}
