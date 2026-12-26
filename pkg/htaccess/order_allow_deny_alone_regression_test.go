package htaccess

import (
	"net"
	"strings"
	"testing"
)

// F72770: "Order Allow,Deny" denies every client no Allow line names, so on its
// own it denies everyone. Without an Allow or Deny line it was treated as no
// access rule at all and the directory was served.
func TestOrderAllowDenyAloneDenies(t *testing.T) {
	client := net.ParseIP("198.51.100.7")
	cases := []struct {
		name, src, method string
		want              AccessDecision
	}{
		{"allow,deny alone", "Order Allow,Deny\n", "GET", AccessDenied},
		{"mutual-failure alone", "Order Mutual-failure\n", "GET", AccessDenied},
		{"inside active IfModule", "<IfModule mod_access_compat.c>\nOrder allow,deny\n</IfModule>\n", "GET", AccessDenied},
		{"inside Limit, method listed", "<Limit POST>\nOrder allow,deny\n</Limit>\n", "POST", AccessDenied},
		{"inside Limit, method not listed", "<Limit POST>\nOrder allow,deny\n</Limit>\n", "GET", AccessUnset},
		// A section's Order combines with the directory's Allow lines.
		{"Limit order, directory Allow", "Allow from all\n<Limit GET>\nOrder allow,deny\n</Limit>\n", "GET", AccessGranted},
		{"Limit order, directory Allow for others", "Allow from 10.0.0.0/8\n<Limit GET>\nOrder allow,deny\n</Limit>\n", "GET", AccessDenied},
		{"directory order, Limit Allow", "Order allow,deny\n<Limit GET>\nAllow from all\n</Limit>\n", "GET", AccessGranted},
		{"directory order, Limit Allow, other method", "Order allow,deny\n<Limit GET>\nAllow from all\n</Limit>\n", "POST", AccessDenied},
		{"deny,allow alone restricts nobody", "Order Deny,Allow\n", "GET", AccessUnset},
		{"with Allow from all", "Order Allow,Deny\nAllow from all\n", "GET", AccessGranted},
		{"Require decides", "Order Allow,Deny\nRequire all granted\n", "GET", AccessGranted},
		{"empty", "", "GET", AccessUnset},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds, err := Parse(strings.NewReader(c.src))
			if err != nil {
				t.Fatal(err)
			}
			if got := Convert(ds).AccessForMethod(client, c.method); got != c.want {
				t.Errorf("access = %v, want %v", got, c.want)
			}
		})
	}

	ds, err := Parse(strings.NewReader("<Files secret.txt>\nOrder allow,deny\n</Files>\n"))
	if err != nil {
		t.Fatal(err)
	}
	rs := Convert(ds)
	if !FilesMatchDeniesForMethod(rs, "secret.txt", client, "GET") {
		t.Error("<Files> with only Order allow,deny must deny the file")
	}
	if FilesMatchDeniesForMethod(rs, "other.txt", client, "GET") {
		t.Error("control: other.txt must not be denied")
	}
}
