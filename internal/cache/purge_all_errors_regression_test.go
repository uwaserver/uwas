package cache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/uwaserver/uwas/internal/logger"
)

type failingDelRedis struct {
	*gatedRedis
	err error
}

func (r failingDelRedis) Del(ctx context.Context, keys ...string) error {
	if r.err != nil {
		return r.err
	}
	return r.gatedRedis.Del(ctx, keys...)
}

// F73005: PurgeAll dropped the errors of the disk and Redis tiers, so callers
// reported a full purge while the entries were still there to be served.
func TestEnginePurgeAllReportsTierErrors(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	redisDown := errors.New("redis down")
	for _, tc := range []struct {
		name     string
		diskFail bool
		redisErr error
	}{{"control: all purged", false, nil}, {"disk fails", true, nil}, {"redis fails", false, redisDown}, {"both fail", true, redisDown}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			e := NewEngine(context.Background(), 1<<20, dir, 1<<20, logger.New("error", "text"))
			sub := filepath.Join(dir, "aa")
			if err := os.MkdirAll(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(sub, "x.cache")
			if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.diskFail {
				if err := os.Chmod(sub, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(sub, 0o755) })
			}
			rc := failingDelRedis{newGatedRedis(), tc.redisErr}
			rc.data["k"] = "{}"
			e.SetRedis(&RedisCache{client: rc})

			err := e.PurgeAll()
			_, statErr := os.Stat(file)
			diskLeft, redisLeft := statErr == nil, len(rc.data) > 0
			t.Logf("disk entry left=%v, redis entry left=%v, err=%v", diskLeft, redisLeft, err)
			// The tier that works is purged whatever the other one does.
			if diskLeft != tc.diskFail || redisLeft != (tc.redisErr != nil) {
				t.Error("wrong tiers purged")
			}
			if (err != nil) != (diskLeft || redisLeft) || tc.redisErr != nil && !errors.Is(err, tc.redisErr) ||
				tc.diskFail && !strings.Contains(err.Error(), "disk cache") {
				t.Errorf("PROBLEM CONFIRMED: err = %v", err)
			}
		})
	}
}
