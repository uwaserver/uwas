package dnsmanager

// ttlAutomatic is the TTL the dashboard and the API use for "automatic", as
// Cloudflare does (0 means the same). To the other providers 1 is one second,
// so it must not reach them (F72893).
const ttlAutomatic = 1

// setTTL adds ttl to a request body, leaving an automatic one out so the
// provider applies the zone's default.
func setTTL(body map[string]interface{}, ttl int) {
	if ttl > ttlAutomatic {
		body["ttl"] = ttl
	}
}
