package admin

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	backupadmin "github.com/uwaserver/uwas/internal/admin/backup"
	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// F73558: a restore replaced uwas.yaml on disk only. The server went on with
// the old configuration, and the next change made in the panel wrote that over
// the restored file.
func TestRestoredConfigSurvivesTheNextChange(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no database clients
	e := newHostConflictEnv(t, nil)
	s := e.s
	setRoot := func(root string) {
		s.configMu.Lock()
		s.config.Global.WebRoot = root
		s.configMu.Unlock()
		if err := s.persistConfig(); err != nil {
			t.Fatal(err)
		}
	}
	onDisk := func() string { b, _ := os.ReadFile(e.cfgPath); return string(b) }
	s.SetReloadFunc(func() error { // as the server does
		cfg, err := config.Load(e.cfgPath)
		if err != nil {
			return err
		}
		s.configMu.Lock()
		s.config = cfg
		s.configMu.Unlock()
		return nil
	})
	mgr := backup.New(config.BackupConfig{Enabled: true, Local: config.BackupLocalConfig{Path: t.TempDir()}}, logger.New("error", "text"))
	mgr.SetPaths(e.cfgPath, "")
	s.backupMgr = mgr

	restored := filepath.Join(t.TempDir(), "restored")
	setRoot(restored)
	info, err := mgr.CreateBackup("local")
	if err != nil {
		t.Fatal(err)
	}
	setRoot(filepath.Join(t.TempDir(), "later"))
	if strings.Contains(onDisk(), restored) {
		t.Fatal("control: the later setting was not saved")
	}

	w := httptest.NewRecorder()
	backupadmin.New(&backupDeps{s: s}).Restore(w, withAdminContext(httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+info.Name+`"}`))))
	if w.Code != 200 || !strings.Contains(onDisk(), restored) {
		t.Fatalf("control: restore %d %s", w.Code, w.Body)
	}
	if err := s.persistConfig(); err != nil { // any change made in the panel
		t.Fatal(err)
	}
	if !strings.Contains(onDisk(), restored) {
		t.Error("the next change in the panel put the old configuration back over the restored one")
	}
}
