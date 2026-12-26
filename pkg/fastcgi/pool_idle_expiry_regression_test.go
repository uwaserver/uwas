package fastcgi

import (
	"context"
	"testing"
	"time"
)

// F72883: an idle connection was checked for expiry only when the next request
// asked for one, so on a site without traffic it stayed open forever, and each
// one occupies a php-fpm worker.
func TestIdleConnectionsExpireWithoutTraffic(t *testing.T) {
	p := NewPool(PoolConfig{MaxLifetime: 50 * time.Millisecond})
	defer p.Close()
	var conns []*poolCloseAccountingConn
	for range 3 {
		c, f := poolCloseAccountingReserve(p)
		conns = append(conns, f)
		p.Put(c)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if active, idle := p.Stats(); active == 0 && idle == 0 {
			break
		}
		if time.Now().After(deadline) {
			active, idle := p.Stats()
			t.Fatalf("active=%d idle=%d long after the lifetime, want 0 0", active, idle)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for i, f := range conns {
		if n := f.closed.Load(); n != 1 {
			t.Errorf("connection %d closed %d times, want once", i, n)
		}
	}
	// The pool goes on working, and expiry with it.
	c, f := poolCloseAccountingReserve(p)
	p.Put(c)
	for f.closed.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a connection returned after an expiry round was never closed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A connection inside its lifetime survives an expiry round and is reused.
func TestIdleExpiryKeepsFreshConnections(t *testing.T) {
	p := NewPool(PoolConfig{})
	defer p.Close()
	old, fOld := poolCloseAccountingReserve(p)
	old.createdAt = time.Now().Add(-time.Hour)
	fresh, fFresh := poolCloseAccountingReserve(p)
	p.Put(old)
	p.Put(fresh)
	p.expireIdle()
	if fOld.closed.Load() != 1 || fFresh.closed.Load() != 0 {
		t.Fatalf("closed: old %d fresh %d, want 1 0", fOld.closed.Load(), fFresh.closed.Load())
	}
	c, err := p.Get(context.Background())
	if err != nil || c != fresh {
		t.Fatalf("Get = %p, %v; want the fresh connection", c, err)
	}
	p.Put(c)
	p.Close()
	p.expireIdle() // after Close: no-op, no panic on the closed channel
	poolCloseAccountingStats(t, p, 0)
}
