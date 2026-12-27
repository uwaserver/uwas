package admin

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// F73185: an appender that saw audit.log over the limit waited for another one
// to roll it, then rolled the new, nearly empty file too: audit.log.3, 10 MB of
// history, was dropped for a few lines.
func TestAuditLogRolledMeanwhileIsNotRolledAgain(t *testing.T) {
	run := func(raced bool) (first, third string) {
		dir := tempConfigDir(t)
		s := testServer()
		s.configPath = filepath.Join(dir, "uwas.yaml")
		path := s.auditLogFile()
		write := func(p, body string) {
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write(path+".1", "gen1")
		write(path+".2", "gen2")
		write(path+".3", "gen3")
		write(path, "active\n")
		if err := os.Truncate(path, auditMaxFileSize+1); err != nil {
			t.Fatal(err)
		}
		auditRotateMu.Lock()
		done := make(chan struct{})
		go func() { s.appendAuditLine(AuditEntry{Action: "late"}); close(done) }()
		// The late appender has the big file open once its line is in it.
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			if info, err := os.Stat(path); err == nil && info.Size() > auditMaxFileSize+1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the entry was not written")
			}
		}
		if raced { // another appender rolls it, a third starts the new file
			for _, r := range [][2]string{{".2", ".3"}, {".1", ".2"}, {"", ".1"}} {
				if err := os.Rename(path+r[0], path+r[1]); err != nil {
					t.Fatal(err)
				}
			}
			write(path, "new\n")
		}
		auditRotateMu.Unlock()
		<-done
		b, _ := os.ReadFile(path + ".3")
		a, _ := os.ReadFile(path)
		return string(a), string(b)
	}
	if active, third := run(false); active != "" || third != "gen2" {
		t.Fatalf("control: a file over the limit is rolled once: %q %q", active, third)
	}
	t.Log("CONTROL OK")
	if active, third := run(true); active != "new\n" || third != "gen2" {
		t.Errorf("EXPECTED: active file kept, audit.log.3 = gen2\nACTUAL: active %q, audit.log.3 = %q\nPROBLEM CONFIRMED", active, third)
	}
}
