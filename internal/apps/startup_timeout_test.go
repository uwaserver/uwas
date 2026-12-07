package apps

import "testing"

// #135: startup_timeout is bounded.
func TestValidateStartupTimeout(t *testing.T) {
	for v, ok := range map[int]bool{0: true, 120: true, MaxStartupTimeout: true, -1: false, MaxStartupTimeout + 1: false} {
		a := &App{Name: "x", Runtime: RuntimeNode, StartupTimeout: v}
		if err := a.Validate(); (err == nil) != ok {
			t.Errorf("StartupTimeout=%d: err=%v, want ok=%v", v, err, ok)
		}
	}
}
