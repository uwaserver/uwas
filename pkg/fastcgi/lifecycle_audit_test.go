package fastcgi

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

var _ = errors.Is
var _ = context.Background
var _ = synctest.Test
var _ = time.Hour

func TestAuditCancelledIdle(t *testing.T) {
	p := NewPool(PoolConfig{})
	defer p.Close()
	c, _ := poolCloseAccountingReserve(p)
	p.Put(c)
	live, err := p.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.Put(live)
	t.Log("CONTROL OK")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := p.Get(ctx)
	if got != nil {
		p.Put(got)
	}
	t.Log("EXPECTED: context canceled ACTUAL:", err)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestAuditExpiryBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPool(PoolConfig{MaxLifetime: time.Second})
		defer p.Close()
		c, f := poolCloseAccountingReserve(p)
		p.Put(c)
		synctest.Wait()
		if f.closed.Load() != 0 {
			t.Fatal("control")
		}
		t.Log("CONTROL OK")
		time.Sleep(time.Second)
		synctest.Wait()
		got := f.closed.Load()
		t.Log("EXPECTED: closed 1 ACTUAL:", got)
		if got != 1 {
			t.Fatal("PROBLEM CONFIRMED")
		}
		t.Log("PROBLEM NOT REPRODUCED")
	})
}
func TestAuditExplicitStatus(t *testing.T) {
	run := func(s string) int {
		r := &Response{}
		r.stdout.WriteString(s)
		code, _, _ := r.ParseHTTP()
		return code
	}
	if run("Location: /next\r\n\r\n") != 302 {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	got := run("Status: 200 OK\r\nLocation: /next\r\n\r\nbody")
	t.Log("EXPECTED: 200 ACTUAL:", got)
	if got != 200 {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
