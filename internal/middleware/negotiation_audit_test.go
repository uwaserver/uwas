package middleware

import "testing"

func TestAuditEncodingWildcard(t *testing.T) {
	if !encodingAccepted("*", "gzip") || encodingAccepted("gzip;q=0,*", "gzip") {
		t.Fatal("wildcard precedence")
	}
}
func TestAuditEncodingQuality(t *testing.T) {
	if selectEncoding("br;q=.1,gzip;q=1") != encodingGzip {
		t.Fatal("quality ignored")
	}
}
