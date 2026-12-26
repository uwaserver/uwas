package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/uwaserver/uwas/internal/cache"
	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/metrics"
)

// F73005: "all purged" was the answer even when the disk tier kept entries.
func TestCachePurgeAllFailureIsReported(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	eng := cache.NewEngine(context.Background(), 1<<20, dir, 1<<20, logger.New("error", "text"))
	s := New(&config.Config{}, logger.New("error", "text"), metrics.New())
	s.SetCache(eng)
	run := func() (bool, string) {
		res, err := s.CallTool("cache_purge", json.RawMessage("{}"))
		return err == nil, fmt.Sprint(res, err)
	}
	if ok, out := run(); !ok {
		t.Fatalf("control: %s", out)
	}
	t.Log("CONTROL OK")
	sub := filepath.Join(dir, "aa")
	if err := os.MkdirAll(filepath.Join(sub, "entry"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(sub, 0o755) })
	ok, out := run()
	t.Logf("EXPECTED: failure reported\nACTUAL: ok=%v %s", ok, out)
	if ok {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
