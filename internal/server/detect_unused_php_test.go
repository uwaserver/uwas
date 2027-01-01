package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/phpmanager"
)

// A server with PHP but no PHP site yet: the panel could not add the first one.
func TestPHPIsFoundWithoutPHPDomains(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "php-cgi8.3")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'PHP 8.3.6 (cgi-fcgi) (built: Jan  1 2026)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(phpmanager.SetCandidatePathsForTesting(bin))
	s := New(testConfig(t.TempDir()), logger.New("error", "text"))
	s.detectUnusedPHP()
	s.wg.Wait()
	if got := s.phpMgr.Installations(); len(got) != 1 || got[0].Version != "8.3.6" {
		t.Fatalf("installations = %+v", got)
	}
}
