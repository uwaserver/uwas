package server

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/uwaserver/uwas/internal/alerting"
	"github.com/uwaserver/uwas/internal/backup"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
)

// Fake docker with a PostgreSQL and a MariaDB container. The PostgreSQL one is
// dumped with the state word "ok" only.
const backupAlertsFakeDocker = `#!/bin/sh
read mode < "$FAKE_DOCKER_STATE"
case "$1" in
ps)
  state=running; [ "$mode" = stopped ] && state=exited
  echo '{"ID":"a","Names":"uwas-db-shop","Image":"mariadb:11","State":"running"}'
  echo '{"ID":"b","Names":"uwas-db-pg","Image":"postgres:16","State":"'$state'"}'
  exit 0;;
exec)
  if [ "$2" = uwas-db-shop ]; then echo "-- MariaDB dump"; exit 0; fi
  if [ "$mode" != ok ]; then echo "pg_dumpall: error: connection failed" >&2; exit 1; fi
  case "$*" in *"exec pg_dumpall -U postgres;"*) echo "-- PostgreSQL database cluster dump"; exit 0;; esac
  exit 1;;
esac
exit 1
`

func newBackupAlertsServer(t *testing.T, mode string) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	bin, state, backups := filepath.Join(dir, "bin"), filepath.Join(dir, "state"), filepath.Join(dir, "backups")
	cfgPath := filepath.Join(dir, "uwas.yaml")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, c := range map[string]string{filepath.Join(bin, "docker"): backupAlertsFakeDocker, state: mode + "\n", cfgPath: "global:\n  log_level: error\n"} {
		if err := os.WriteFile(p, []byte(c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin) // no mysqldump: the host itself has no databases
	t.Setenv("FAKE_DOCKER_STATE", state)
	s := New(&config.Config{Global: config.GlobalConfig{
		Alerting: config.AlertingConfig{Enabled: true},
		Backup:   config.BackupConfig{Enabled: true, Provider: "local", Keep: 1, Local: config.BackupLocalConfig{Path: backups}},
	}}, logger.New("error", "text"))
	s.SetConfigPath(cfgPath)
	t.Cleanup(func() { s.backupMgr.Stop(); s.cancel(); backup.SetDockerDumpFunc(nil) })
	return s, backups
}

func backupEntry(t *testing.T, archive, name string) string {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == name {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
}

// F73781: a full backup passed over PostgreSQL containers without a word.
func TestFullBackupHoldsPostgresContainers(t *testing.T) {
	s, dir := newBackupAlertsServer(t, "ok")
	info, err := s.backupMgr.CreateBackup("local")
	if err != nil || len(info.Warnings) != 0 {
		t.Fatalf("backup: %+v, %v", info, err)
	}
	archive := filepath.Join(dir, info.Name)
	if got := backupEntry(t, archive, "databases/docker-shop.sql"); got != "-- MariaDB dump\n" {
		t.Fatalf("control: MariaDB dump %q", got)
	}
	if got := backupEntry(t, archive, "databases/docker-pg.sql"); got != "-- PostgreSQL database cluster dump\n" {
		t.Errorf("PostgreSQL dump %q", got)
	}

	// One that cannot be dumped is named, and does not displace the older backup.
	for mode, want := range map[string]string{"fail": "connection failed", "stopped": "uwas-db-pg: container not running"} {
		s, dir := newBackupAlertsServer(t, mode)
		for range 2 {
			info, err := s.backupMgr.CreateBackup("local")
			if err != nil || !strings.Contains(strings.Join(info.Warnings, "; "), want) {
				t.Errorf("%s: %+v, %v; want a warning with %q", mode, info, err, want)
			}
		}
		if items, err := backup.NewLocalProvider(dir).List(context.Background()); err != nil || len(items) != 2 {
			t.Errorf("%s: %d backups kept, %v; want 2", mode, len(items), err)
		}
	}
}

// F73782: a scheduled backup that failed, or lacks something, reached only the
// log and the webhooks; the alert channels said nothing.
func TestScheduledBackupTroubleRaisesAnAlert(t *testing.T) {
	run := func(s *Server) []alerting.Alert {
		// The scheduler is held in its callback until Stop, so no second run
		// outlives this server.
		done, stopped := make(chan struct{}), make(chan struct{})
		cb := s.onScheduledBackup
		s.backupMgr.SetOnBackup(func(info *backup.BackupInfo, err error) { cb(info, err); done <- struct{}{}; <-stopped })
		s.backupMgr.ScheduleBackup(time.Second)
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("the scheduled backup did not run")
		}
		s.backupMgr.Stop()
		close(stopped)
		return s.alerter.Alerts()
	}

	good, _ := newBackupAlertsServer(t, "ok")
	if a := run(good); len(a) != 0 {
		t.Errorf("complete backup: alerts %+v", a)
	}
	partial, _ := newBackupAlertsServer(t, "fail")
	if a := run(partial); len(a) == 0 || a[0].Type != "backup_incomplete" || !strings.Contains(a[0].Message, "connection failed") {
		t.Errorf("incomplete backup: alerts %+v", a)
	}
	broken, dir := newBackupAlertsServer(t, "ok")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o644); err != nil { // not a directory
		t.Fatal(err)
	}
	if a := run(broken); len(a) == 0 || a[0].Type != "backup_failed" || a[0].Level != "critical" {
		t.Errorf("failed backup: alerts %+v", a)
	}
}
