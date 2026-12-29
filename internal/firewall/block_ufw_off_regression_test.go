package firewall

import (
	"os/exec"
	"strings"
	"testing"
)

// F73592: with ufw installed but off, Ubuntu's default, a block was only staged
// in ufw and never reached the kernel.
func TestBlockIPReachesKernelWhileUFWIsOff(t *testing.T) {
	for _, tc := range []struct{ ip, bin string }{{"203.0.113.9", "iptables"}, {"2001:db8::9", "ip6tables"}} {
		for _, active := range []bool{false, true} {
			ipt := installFakeIPTables(t)
			fakeIPT := execCommandFn
			var ufwCalls []string
			status := "Status: inactive"
			if active {
				status = "Status: active"
			}
			execLookPathFn = func(file string) (string, error) { return "/usr/sbin/" + file, nil }
			execCommandFn = func(name string, arg ...string) *exec.Cmd {
				if name != "ufw" {
					return fakeIPT(name, arg...)
				}
				if arg[0] == "status" {
					return exec.Command("echo", status)
				}
				ufwCalls = append(ufwCalls, strings.Join(arg, " "))
				return exec.Command("true")
			}
			if err := BlockIP(tc.ip, ""); err != nil {
				t.Fatal(err)
			}
			if active {
				if len(ufwCalls) != 1 || ipt.remaining() != 0 {
					t.Errorf("active ufw: ufw calls %v, iptables %v", ufwCalls, ipt.rules)
				}
			} else if ipt.rules[tc.bin+"|INPUT -s "+tc.ip+" -j DROP"] != 1 {
				t.Errorf("PROBLEM CONFIRMED: %s is not blocked in the kernel, ufw calls %v", tc.ip, ufwCalls)
			}
			// Lifted also when ufw was turned on in between.
			status = "Status: active"
			if err := UnblockIP(tc.ip); err != nil {
				t.Fatal(err)
			}
			if ipt.remaining() != 0 {
				t.Errorf("%s stays blocked: %v", tc.ip, ipt.rules)
			}
		}
	}
}
