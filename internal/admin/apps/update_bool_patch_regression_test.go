package apps

import (
	"net/http"
	"testing"
)

// F72767: Partial PUT in Handler.Update must preserve AutoRestart and Disabled
// when omitted from the JSON body.
func TestUpdatePreservesOmittedBooleanFlags(t *testing.T) {
	h, mgr := updInvalidSetup(t, "demo", false)
	def, err := mgr.Store().Get("demo")
	if err != nil || def == nil {
		t.Fatalf("Store.Get: %v", err)
	}
	def.AutoRestart = true
	def.Disabled = true
	if err := mgr.Register(def); err != nil {
		t.Fatalf("Register: %v", err)
	}

	code := updInvalidPut(h, "demo", `{"description":"updated desc"}`)
	if code != http.StatusOK {
		t.Fatalf("Update status = %d, want 200", code)
	}

	got, err := mgr.Store().Get("demo")
	if err != nil || got == nil {
		t.Fatalf("Store.Get after update: %v", err)
	}
	if !got.AutoRestart {
		t.Fatal("AutoRestart was silently cleared by partial PUT")
	}
	if !got.Disabled {
		t.Fatal("Disabled was silently cleared by partial PUT")
	}
}
