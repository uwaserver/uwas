package fastcgi

import (
	"testing"
	"testing/synctest"
	"time"
)

// F73844: every returned connection took all idle ones out of the pool to find
// the next expiry. A request that came meanwhile saw an empty pool and dialed.
func TestPutKeepsTheExpiryThatComesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPool(PoolConfig{MaxLifetime: time.Minute})
		defer p.Close()
		old, oldConn := poolCloseAccountingReserve(p)
		time.Sleep(50 * time.Second)
		fresh, freshConn := poolCloseAccountingReserve(p)
		p.Put(fresh)
		first := p.expiry
		busy, _ := poolCloseAccountingReserve(p)
		p.Put(busy)
		if p.expiry != first {
			t.Error("a connection that expires later set the timer again")
		}
		p.Put(old) // 10 s left of its lifetime: this one comes first
		time.Sleep(11 * time.Second)
		synctest.Wait()
		if oldConn.closed.Load() != 1 || freshConn.closed.Load() != 0 {
			t.Errorf("closed: old %d, fresh %d", oldConn.closed.Load(), freshConn.closed.Load())
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if freshConn.closed.Load() != 1 {
			t.Error("the idle connection was not closed after the first run")
		}
	})
}

// F73845: only a status that is no three-digit number is malformed. What
// follows the number was never looked at, and scripts separate it freely.
func TestStatusSeparators(t *testing.T) {
	for status, want := range map[string]int{
		"404": 404, "404 Not Found": 404, "404\tNot Found": 404, "404;gone": 404,
		"4040 x": 502, "40": 502, "abc": 502,
	} {
		r := &Response{}
		r.stdout.WriteString("Status: " + status + "\r\n\r\nbody")
		if code, _, _ := r.ParseHTTP(); code != want {
			t.Errorf("Status %q: %d, want %d", status, code, want)
		}
	}
}
