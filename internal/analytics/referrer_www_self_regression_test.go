package analytics

import "testing"

// F72850: a site answers on its apex and www names, so in-site clicks on the
// www name were listed as the site's own top referrer.
func TestRecordFullExcludesWWWSelfReferrer(t *testing.T) {
	for host, twin := range map[string]string{"example.com": "www.example.com", "www.example.org": "example.org"} {
		c := New()
		c.RecordFull(host, "/", "192.0.2.1:1", "https://"+twin+"/page", "", 200, 1)
		c.RecordFull(host, "/", "192.0.2.1:1", "https://blog."+twin+"/", "", 200, 1)
		if got := c.GetHost(host).TopReferrers; len(got) != 1 || got["blog."+twin] != 1 {
			t.Errorf("%s: referrers = %v, want only blog.%s", host, got, twin)
		}
	}
}
