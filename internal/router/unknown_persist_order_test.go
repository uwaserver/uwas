package router

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Regression test for F70400: concurrent Block calls must leave every blocked
// host in the persisted list. saveBlocked used to snapshot under the lock and
// rename after releasing it, so an older snapshot could rename over a newer
// one and the next start silently unblocked the lost hosts.
func TestConcurrentBlockPersistsEveryHost(t *testing.T) {
	const workers, rounds = 16, 40
	for round := 0; round < rounds; round++ {
		p := filepath.Join(t.TempDir(), "blocked-hosts.txt")
		tr := NewUnknownHostTracker()
		tr.SetPersistPath(p)

		start := make(chan struct{})
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				<-start
				tr.Block(fmt.Sprintf("h%02d.test", w))
			}(w)
		}
		close(start)
		wg.Wait()

		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("round %d: read persisted list: %v", round, err)
		}
		if got := len(strings.Fields(string(data))); got != workers {
			t.Fatalf("round %d: persisted %d of %d blocked hosts:\n%s", round, got, workers, data)
		}
	}
}
