package phpmanager

import "testing"

// #152: after a patch update a domain on the old release reports the installed
// release of its branch; a domain whose branch is gone keeps its number.
func TestRefreshDomainVersionsAfterPatchUpdate(t *testing.T) {
	m := New(testLogger())
	m.domainMap["a.test"] = &domainInstance{domain: "a.test", version: "8.5.12", configOverrides: map[string]string{}}
	m.domainMap["b.test"] = &domainInstance{domain: "b.test", version: "7.4.33", configOverrides: map[string]string{}}
	m.refreshDomainVersions([]PHPInstall{{Version: "8.5.13", SAPI: "fpm-fcgi"}, {Version: "8.4.27", SAPI: "fpm-fcgi"}})
	if v := m.domainMap["a.test"].version; v != "8.5.13" {
		t.Fatalf("a.test version = %s, want 8.5.13", v)
	}
	if v := m.domainMap["b.test"].version; v != "7.4.33" {
		t.Fatalf("b.test version = %s, want unchanged 7.4.33", v)
	}
}
