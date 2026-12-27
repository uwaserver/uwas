package admin

import (
	"strings"
	"testing"
)

// F73245: `compose ps -q` prints full container IDs, `compose ps --format json`
// 12 characters (its --no-trunc is off). The two never matched, so the process
// list named containers by ID instead of by service.
func TestSoftwareProcessesNameTheirService(t *testing.T) {
	inst := softwareInstanceForTest(t, "kuma")
	id := strings.Repeat("0123456789abcdef", 4)
	for _, tc := range []struct{ name, jsonID string }{
		{"control: full ID", id},
		{"ID as compose prints it", id[:12]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeSoftwareDocker(t, func(call string) string {
				switch {
				case strings.Contains(call, "ps -q"):
					return "echo " + id
				case strings.Contains(call, "ps --format json"):
					return `echo '{"ID":"` + tc.jsonID + `","Name":"uwas-kuma-app-1","Service":"app","State":"running"}'`
				case strings.Contains(call, "docker top "):
					return `printf 'UID PID PPID C STIME TTY TIME CMD\nroot 101 1 0 12:00 ? 00:00:01 node\n'`
				}
				return "true"
			})
			got, err := collectSoftwareProcesses(inst)
			if err != nil || len(got) != 1 || got[0].PID != "101" {
				t.Fatalf("processes = %+v, %v", got, err)
			}
			if got[0].Service != "app" || got[0].ContainerName != "uwas-kuma-app-1" {
				t.Fatalf("EXPECTED: service app\nACTUAL: %+v\nPROBLEM CONFIRMED", got[0])
			}
			t.Log("CONTROL OK")
		})
	}
}
