package alerting

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73019: a 301/302/303 turned the alert's POST into a GET without a body, and
// the 200 behind it counted as a delivery.
func TestWebhookRedirectThatDropsTheAlertFails(t *testing.T) {
	for _, code := range []int{307, 301, 302, 303} {
		delivered := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hook" {
				http.Redirect(w, r, "/final", code)
				return
			}
			b, _ := io.ReadAll(r.Body)
			delivered = r.Method == http.MethodPost && len(b) > 0
		}))
		a := New(true, srv.URL+"/hook", nil, logger.New("error", "text"))
		a.urlSafetyCheck, a.dialControl = nil, nil
		err := a.sendWebhook(Alert{Level: "warning", Type: "t", Host: "h", Message: "m"})
		srv.Close()
		t.Logf("%d: EXPECTED: err==nil only if delivered  ACTUAL: delivered=%v err=%v", code, delivered, err)
		if code == 307 {
			if !delivered || err != nil {
				t.Fatalf("control: 307 not followed: %v", err)
			}
			t.Log("CONTROL OK")
		}
		if delivered != (err == nil) {
			t.Errorf("%d: PROBLEM CONFIRMED: delivered=%v but err=%v", code, delivered, err)
		}
	}
}
