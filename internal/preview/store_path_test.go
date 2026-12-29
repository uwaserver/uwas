package preview

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorePathSwitch(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "original.json")
	rejected := filepath.Join(dir, "rejected.json")
	if err := os.WriteFile(original, []byte(`[{"host":"p-x.test","domain":"site.test","token":"a"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rejected, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewStore()
	if err := s.SetPath(original); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPath(filepath.Join(dir, "missing.json")); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("a"); ok {
		t.Error("missing file retained previous entries")
	}

	if err := s.SetPath(original); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPath(rejected); err == nil {
		t.Fatal("accepted malformed JSON")
	}
	if ok, err := s.Revoke("a"); err != nil || !ok {
		t.Fatalf("revoke after failed load: %v, %v", ok, err)
	}
	if data, err := os.ReadFile(rejected); err != nil || string(data) != "{" {
		t.Errorf("rejected file changed: %q, %v", data, err)
	}
	if err := s.SetPath(original); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("a"); ok {
		t.Error("revocation not saved to original store")
	}
}
