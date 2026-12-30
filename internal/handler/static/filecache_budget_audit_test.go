package static

import (
	"fmt"
	"testing"
	"time"
)

func TestFileCacheBudgetF73861(t *testing.T) {
	fc := newFileCache(8192, 1024, time.Hour)
	fc.put(&fileEntry{path: "control", body: []byte("ok"), size: 2})
	if fc.get("control", nil) == nil {
		t.Fatal("control admission")
	}
	t.Log("CONTROL OK")
	for i := range 512 {
		fc.put(&fileEntry{path: fmt.Sprintf("/empty-file-number-%06d", i)})
	}
	var retainedPaths int64
	for i := range fc.shards {
		sh := &fc.shards[i]
		sh.mu.Lock()
		for p := range sh.items {
			retainedPaths += int64(len(p))
		}
		sh.mu.Unlock()
	}
	t.Log("EXPECTED: retained key bytes <= 1024 ACTUAL:", retainedPaths, "reported:", fc.used.Load())
	if retainedPaths > fc.maxBytes {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}

func TestFileCacheBudgetF73862(t *testing.T) {
	fc := newFileCache(8192, 1024, time.Hour)
	key := func(shard int) string {
		for i := 0; i < 10000; i++ {
			s := fmt.Sprintf("/file-%d", i)
			if fc.shard(s) == &fc.shards[shard] {
				return s
			}
		}
		t.Fatal("no shard key")
		return ""
	}
	warm, big := key(0), key(63)
	fc.put(&fileEntry{path: warm, body: make([]byte, 100), size: 100})
	fc.put(&fileEntry{path: "too-large", body: make([]byte, 8193), size: 8193})
	if fc.get(warm, nil) == nil {
		t.Fatal("control admission")
	}
	t.Log("CONTROL OK")
	fc.put(&fileEntry{path: big, body: make([]byte, 2048), size: 2048})
	got := fc.get(warm, nil)
	t.Log("EXPECTED: warm file retained ACTUAL:", got != nil)
	if got == nil {
		t.Fatal("PROBLEM CONFIRMED")
	}
	if fc.get(big, nil) != nil {
		t.Fatal("unretainable file admitted")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
