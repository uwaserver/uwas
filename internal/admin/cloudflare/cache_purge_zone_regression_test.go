package cloudflare

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// F73016: a URL purge was sent to every zone of the account in turn and stopped
// at the first one that refused the URL, so the zone it belongs to might never
// be reached; a URL of no zone at all could be reported as purged.
func TestPurgeCacheSendsURLToItsOwnZone(t *testing.T) {
	const zones = `{"success":true,"result":[
		{"id":"zA","name":"a.example","status":"active"},
		{"id":"zOld","name":"b.example","status":"moved"},
		{"id":"zB","name":"b.example","status":"active"},
		{"id":"zSub","name":"dev.b.example","status":"active"},
		{"id":"zI","name":"xn--mnchen-3ya.example","status":"active"}],"result_info":{"total_pages":1}}`
	for name, tc := range map[string]struct {
		url        string
		everything bool
		want       []string
	}{
		"first zone of the list": {url: "https://a.example/x.css", want: []string{"zA"}},
		"apex":                   {url: "https://b.example/x.css", want: []string{"zB"}},
		"subdomain":              {url: "https://www.b.example/x.css", want: []string{"zB"}},
		"longest zone name":      {url: "https://www.dev.b.example/x.css", want: []string{"zSub"}},
		"case, port and dot":     {url: "https://WWW.B.Example.:8443/x.css", want: []string{"zB"}},
		"unicode host":           {url: "https://münchen.example/x.css", want: []string{"zI"}},
		"suffix of a label":      {url: "https://notb.example/x.css"},
		"foreign host":           {url: "https://c.test/x.css"},
		"no host":                {url: "b.example/x.css"},
		"control: everything":    {everything: true, want: []string{"zA", "zOld", "zB", "zSub", "zI"}},
	} {
		t.Run(name, func(t *testing.T) {
			var hit []string
			client := &http.Client{Transport: purgeRT(func(r *http.Request) (*http.Response, error) {
				code, body := http.StatusOK, zones
				if r.Method == http.MethodPost {
					id := strings.Split(r.URL.Path, "/")[4]
					hit = append(hit, id)
					sent, _ := io.ReadAll(r.Body)
					if !tc.everything && !strings.Contains(string(sent), tc.url) {
						t.Errorf("body %s lacks the url", sent)
					}
					body = `{"success":true}`
					if !tc.everything && (len(tc.want) == 0 || id != tc.want[0]) {
						code, body = http.StatusBadRequest, `{"success":false}` // not this zone's URL
					}
				}
				return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			err := PurgeCacheWithClient(client, "t", tc.url, tc.everything)
			if !reflect.DeepEqual(hit, tc.want) {
				t.Errorf("purged zones %v, want %v (err %v)", hit, tc.want, err)
			}
			if (err != nil) != (len(tc.want) == 0) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

type noZoneDeps struct{ *tsDeps }

func (noZoneDeps) PurgeCache(_, url string, _ bool) error {
	_, err := zoneForURL([]Zone{{ID: "zA", Name: "a.example"}}, url)
	return err
}

// A URL outside the account's zones is the caller's mistake, not a server fault.
func TestCachePurgeForeignURLIs400(t *testing.T) {
	d := noZoneDeps{newTSDeps(&State{Connected: true, Token: "t", AccountID: "a"})}
	for url, want := range map[string]int{"https://a.example/x": http.StatusOK, "https://c.test/x": http.StatusBadRequest} {
		rec := httptest.NewRecorder()
		New(d).CachePurge(rec, tsReq(http.MethodPost, `{"url":"`+url+`"}`, ""))
		if rec.Code != want {
			t.Errorf("%s: status %d, want %d (%s)", url, rec.Code, want, rec.Body)
		}
	}
}
