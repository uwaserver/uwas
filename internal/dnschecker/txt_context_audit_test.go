package dnschecker

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTXTTimeoutCancelsResolverF73882(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		saveAndRestore(t)
		lookupHost = func(string) ([]string, error) { return []string{"203.0.113.7"}, nil }
		lookupCNAME = func(h string) (string, error) { return h + ".", nil }
		lookupMX = func(string) ([]*net.MX, error) { return nil, nil }
		lookupNS = func(string) ([]*net.NS, error) { return nil, nil }
		interfaceAddrs = func() ([]net.Addr, error) { return []net.Addr{&net.IPAddr{IP: net.ParseIP("203.0.113.7")}}, nil }
		orig := net.DefaultResolver
		defer func() { net.DefaultResolver = orig }()
		var hold atomic.Bool
		var calls atomic.Int64
		started := make(chan context.Context, 1)
		release := make(chan struct{})
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			calls.Add(1)
			if !hold.Load() {
				return nil, errors.New("offline control")
			}
			select {
			case started <- ctx:
			default:
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, errors.New("fake resolver released")
			}
		}}
		control := Check("f73882.invalid")
		if len(control.TXT) != 0 || calls.Load() == 0 {
			t.Fatal("control", control, calls.Load())
		}
		hold.Store(true)
		txtTimeout = time.Second
		done := make(chan Result, 1)
		go func() { done <- Check("f73882.invalid") }()
		dialCtx := <-started
		time.Sleep(txtTimeout)
		<-done
		synctest.Wait()
		canceled := dialCtx.Err() != nil
		close(release)
		synctest.Wait()
		t.Log("EXPECTED: DNS context canceled after Check timeout ACTUAL:", canceled)
		if !canceled {
			t.Fatal("TXT resolver context remains active after check timeout")
		}

	})
}
