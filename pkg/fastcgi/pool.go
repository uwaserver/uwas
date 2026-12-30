package fastcgi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrPoolClosed is returned by Get when the pool has been closed.
var ErrPoolClosed = errors.New("connection pool is closed")

// Pool manages a pool of FastCGI connections.
type Pool struct {
	network          string // "unix" or "tcp"
	address          string // socket path or host:port
	maxIdle          int
	maxOpen          int
	maxLife          time.Duration
	maxResponseBytes int64
	noReuse          bool
	idle             chan *conn
	freed            chan struct{} // wakes Get waiters when a slot is released
	active           atomic.Int32
	mu               sync.Mutex
	closed           bool
	expiry           *time.Timer // runs expireIdle; nil while no idle connection awaits it
	expiryAt         time.Time   // when it does
}

// maxIdleTime is how long a connection may sit unused in the pool.
const maxIdleTime = 30 * time.Second

// expired reports whether an idle connection must be closed instead of reused.
func (p *Pool) expired(c *conn) bool {
	return time.Since(c.usedAt) >= maxIdleTime || time.Since(c.createdAt) >= p.maxLife
}

type conn struct {
	netConn   net.Conn
	createdAt time.Time
	usedAt    time.Time
	reused    bool // handed out from the idle pool, not freshly dialed
}

// PoolConfig configures a connection pool.
type PoolConfig struct {
	Address     string        // "unix:/var/run/php-fpm.sock" or "tcp:127.0.0.1:9000"
	MaxIdle     int           // max idle connections (default 10)
	MaxOpen     int           // max total connections (default 64)
	MaxLifetime time.Duration // max connection lifetime (default 5m)
	// MaxResponseBytes caps how much a single request may buffer from the
	// FastCGI peer before Execute aborts with ErrResponseTooLarge. Without
	// a cap, a peer that streams stdout records without ever sending
	// FCGI_END_REQUEST is bounded only by the socket deadline — on a fast
	// local socket that is tens of GB, i.e. fatal OOM.
	MaxResponseBytes int64 // default 64 MiB
	// NoReuse makes every request use a connection of its own. A php-fpm (or
	// php-cgi) worker serves one connection until it is closed, so a kept idle
	// one takes the worker away from requests waiting on other connections.
	NoReuse bool
}

// NewPool creates a new connection pool.
func NewPool(cfg PoolConfig) *Pool {
	network, address := parseAddress(cfg.Address)

	maxIdle := cfg.MaxIdle
	if maxIdle <= 0 {
		maxIdle = 10
	}
	maxOpen := cfg.MaxOpen
	if maxOpen <= 0 {
		maxOpen = 64
	}
	maxLife := cfg.MaxLifetime
	if maxLife <= 0 {
		maxLife = 5 * time.Minute
	}
	maxResponseBytes := cfg.MaxResponseBytes
	if maxResponseBytes <= 0 {
		maxResponseBytes = 64 << 20 // 64 MiB
	}

	return &Pool{
		network:          network,
		address:          address,
		maxIdle:          maxIdle,
		maxOpen:          maxOpen,
		maxLife:          maxLife,
		maxResponseBytes: maxResponseBytes,
		noReuse:          cfg.NoReuse,
		idle:             make(chan *conn, maxIdle),
		freed:            make(chan struct{}, maxOpen),
	}
}

// Get returns an idle connection or creates a new one.
func (p *Pool) Get(ctx context.Context) (*conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 1. Try idle connection
	for {
		select {
		case c, ok := <-p.idle:
			if !ok {
				// Close() closed the channel; a nil receive must not be used.
				return nil, ErrPoolClosed
			}
			// Check if stale
			if p.expired(c) {
				c.netConn.Close()
				p.release()
				continue
			}
			c.usedAt = time.Now()
			c.reused = true
			return c, nil
		default:
			goto create
		}
	}

create:
	// 2. Reserve a slot atomically before dialing so concurrent callers
	// cannot all pass the limit check and exceed maxOpen.
	if p.reserve() {
		return p.create(ctx)
	}

	// 3. Wait for an idle connection or a released slot, with timeout
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case c, ok := <-p.idle:
			if !ok {
				return nil, ErrPoolClosed
			}
			// Same lifetime rule as the idle fast path: under sustained
			// saturation every connection is handed waiter to waiter and
			// would otherwise never be retired.
			if p.expired(c) {
				c.netConn.Close()
				p.release()
				continue
			}
			c.usedAt = time.Now()
			c.reused = true
			return c, nil
		case <-p.freed:
			if p.reserve() {
				return p.create(ctx)
			}
		case <-timer.C:
			return nil, fmt.Errorf("connection pool exhausted (max %d)", p.maxOpen)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// reserve claims a connection slot if one is free. It retries a lost CAS
// while a slot remains, so a woken waiter cannot miss a free slot.
func (p *Pool) reserve() bool {
	for {
		active := p.active.Load()
		if int(active) >= p.maxOpen {
			return false
		}
		if p.active.CompareAndSwap(active, active+1) {
			return true
		}
	}
}

// release gives back one connection slot and wakes a waiting Get.
func (p *Pool) release() {
	p.active.Add(-1)
	select {
	case p.freed <- struct{}{}:
	default:
	}
}

// Put returns a connection to the pool.
func (p *Pool) Put(c *conn) {
	if c == nil {
		return
	}
	c.usedAt = time.Now()
	if p.noReuse || p.expired(c) { // its lifetime ended during the request
		p.Discard(c)
		return
	}
	expiresAt := p.expiresAt(c) // once in idle, c belongs to whoever takes it
	// Hold mu across the closed check and the send so we can't race Close()'s
	// close(p.idle): a select-send on a closed channel takes the send case and
	// panics rather than the default. Close() takes mu before closing, so while
	// we hold it the channel can't be closed under us.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		c.netConn.Close()
		p.release()
		return
	}
	select {
	case p.idle <- c:
		p.scheduleExpiry(expiresAt)
		p.mu.Unlock()
	default:
		// Pool full
		p.mu.Unlock()
		c.netConn.Close()
		p.release()
	}
}

// expiresAt is when the idle connection c has to be closed.
func (p *Pool) expiresAt(c *conn) time.Time {
	idle, life := c.usedAt.Add(maxIdleTime), c.createdAt.Add(p.maxLife)
	if life.Before(idle) {
		return life
	}
	return idle
}

// scheduleExpiry makes expireIdle run at the time at, unless it runs earlier
// already: it then arranges the next run itself. Callers hold p.mu.
func (p *Pool) scheduleExpiry(at time.Time) {
	if p.expiry != nil && (!at.Before(p.expiryAt) || !p.expiry.Stop()) {
		return
	}
	p.expiryAt = at
	p.expiry = time.AfterFunc(max(0, time.Until(at)), p.expireIdle)
}

// expireIdle closes the idle connections past their lifetime. Get checks it
// too, but only when a request comes: on a site without traffic the
// connections stayed open forever, each occupying a php-fpm worker (F72883).
func (p *Pool) expireIdle() {
	p.mu.Lock()
	p.expiry = nil
	if p.closed {
		p.mu.Unlock()
		return
	}
	var stale []*conn
	var next time.Time
scan:
	for n := len(p.idle); n > 0; n-- {
		select {
		case c := <-p.idle:
			if p.expired(c) {
				stale = append(stale, c)
			} else {
				if at := p.expiresAt(c); next.IsZero() || at.Before(next) {
					next = at
				}
				p.idle <- c // has room: only Put adds to it, under p.mu
			}
		default:
			break scan // taken by Get meanwhile
		}
	}
	if !next.IsZero() {
		p.scheduleExpiry(next)
	}
	p.mu.Unlock()
	for _, c := range stale {
		c.netConn.Close()
		p.release()
	}
}

// Discard closes a connection without returning it to the pool.
func (p *Pool) Discard(c *conn) {
	if c == nil {
		return
	}
	c.netConn.Close()
	p.release()
}

// Close drains and closes all connections. Idempotent.
func (p *Pool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.expiry != nil {
		p.expiry.Stop()
	}
	p.mu.Unlock()

	close(p.idle)
	for c := range p.idle {
		c.netConn.Close()
		p.active.Add(-1)
	}
}

// Stats returns current pool statistics.
func (p *Pool) Stats() (active, idle int) {
	return int(p.active.Load()), len(p.idle)
}

func (p *Pool) create(ctx context.Context) (*conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	nc, err := d.DialContext(ctx, p.network, p.address)
	if err != nil {
		p.release()
		return nil, fmt.Errorf("dial %s %s: %w", p.network, p.address, err)
	}

	return &conn{
		netConn:   nc,
		createdAt: time.Now(),
		usedAt:    time.Now(),
	}, nil
}

// parseAddress splits "unix:/path" or "tcp:host:port" into network and address.
// The URL forms "unix:///path" and "tcp://host:port" name the same (F72881).
func parseAddress(addr string) (network, address string) {
	if strings.HasPrefix(addr, "unix:") {
		return "unix", strings.TrimPrefix(addr[5:], "//")
	}
	if strings.HasPrefix(addr, "tcp:") {
		return "tcp", strings.TrimPrefix(addr[4:], "//")
	}
	// Default: if it starts with / it's unix, otherwise tcp
	if strings.HasPrefix(addr, "/") {
		return "unix", addr
	}
	return "tcp", addr
}
