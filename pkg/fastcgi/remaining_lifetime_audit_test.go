package fastcgi

import (
	"testing"
	"testing/synctest"
	"time"
)

var _ = synctest.Test
var _ = time.Hour

func TestAuditRemainingLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPool(PoolConfig{MaxLifetime: time.Second})
		defer p.Close()
		c, f := poolCloseAccountingReserve(p)
		time.Sleep(900 * time.Millisecond)
		p.Put(c)
		synctest.Wait()
		if f.closed.Load() != 0 {
			t.Fatal("control")
		}
		t.Log("CONTROL OK")
		time.Sleep(101 * time.Millisecond)
		synctest.Wait()
		got := f.closed.Load()
		t.Log("EXPECTED: closed after original lifetime ACTUAL:", got)
		if got != 1 {
			t.Fatal("PROBLEM CONFIRMED")
		}
		t.Log("PROBLEM NOT REPRODUCED")
	})
}
func TestAuditMalformedStatus(t *testing.T) {
	run := func(s string) int {
		r := &Response{}
		r.stdout.WriteString("Status: " + s + "\r\n\r\nbody")
		c, _, _ := r.ParseHTTP()
		return c
	}
	if run("200 OK") != 200 {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := run("2000 Broken")
	t.Log("EXPECTED: 502 ACTUAL:", got)
	if got != 502 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
