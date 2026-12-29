package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

// F73732: the inline event handler rule matched the tail of longer parameter
// names, so a payment or SSO return URL carrying "transactionError=" was
// answered 403 as an XSS attempt.
func TestWAFEventHandlerRuleNeedsAWholeName(t *testing.T) {
	guard := DomainWAFGuard(logger.New("error", "text"), nil, nil, nil)
	for query, pass := range map[string]bool{
		"transactionError=timeout": true,
		"connectionerror=1":        true,
		"buttonClick=save":         true,
		"sectionLoad=2":            true,
		"a=1&versionload=3":        true,

		// Everything an attribute name can follow is still an attack.
		"onerror=alert(1)":                  false,
		"q=onclick=alert(1)":                false,
		"q=%3Cimg+src%3Dx+onerror%3D1":      false,
		"q=%3Cimg%0aonerror%3D1":            false,
		"q=%22onclick%3D1":                  false,
		"q='onclick=1":                      false,
		"q=%3Csvg/onload=1":                 false,
		"q=x1onclick=1":                     false,
		"q=x_onclick=1":                     false,
		"q=%2520onclick=1":                  false,
		"q=%250aonclick=1":                  false, // decoded twice by the application
		"q=%253Csvg%250conload=1":           false,
		`q=%22,%22b\nonclick=1`:             false, // JSON escapes
		`q=%3Csvg\u000aonload=1`:            false,
		`q=%3Csvg\x0aonload=1`:              false,
		"q=%3Csvg%26%23xaonload=1":          false, // HTML references
		"q=%3Csvg%26%23x0a;onload=1":        false,
		"q=%3Csvg%25u000aonload=1":          false,
		"q=%3Csvg%25250aonload=1":           false, // any depth of encoding
		"q=%255cnonclick=1":                 false,
		"q=%2526%2523xaonload=1":            false,
		"q=%3Csvg%09OnLoad%20%3D1":          false,
		"q=%3Cb%3Eonmouseover%3D1":          false,
		"transactionError=1&q=%20onload%3D": false,
	} {
		r := httptest.NewRequest("GET", "/return", nil)
		r.URL.RawQuery = query
		if got := guard(httptest.NewRecorder(), r); got != pass {
			t.Errorf("%s: passed = %v, want %v", query, got, pass)
		}
	}
}
