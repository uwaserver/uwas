package admin

import (
	"net/http/httptest"
	"testing"
)

// #167: the Audit Log's IP column was empty because global.audit.record_ip is
// off by default and the panel had no way to turn it on. The settings API now
// carries the key, and a save takes effect for the next entry.
func TestSettingsAuditRecordIPRoundTrip(t *testing.T) {
	s := settingsTestServer(t)

	if v, ok := settingsBody(t, s)["global.audit.record_ip"]; !ok || v != false {
		t.Fatalf("GET global.audit.record_ip = %v (present=%v), want false", v, ok)
	}

	putSettings(t, s, `{"global.audit.record_ip": true}`)
	if !s.config.Global.Audit.RecordIP {
		t.Fatal("PUT did not store global.audit.record_ip")
	}
	if v := settingsBody(t, s)["global.audit.record_ip"]; v != true {
		t.Fatalf("GET after PUT = %v, want true", v)
	}

	req := httptest.NewRequest("POST", "/api/v1/anything", nil)
	req.RemoteAddr = "203.0.113.7:4321"
	s.recordAuditR(req, "test.action", "", true)
	entries := s.auditBuf.Snapshot()
	if len(entries) == 0 || entries[len(entries)-1].IP != "203.0.113.7" {
		t.Fatalf("last audit entry IP = %+v, want 203.0.113.7", entries)
	}
}
