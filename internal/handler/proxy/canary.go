package proxy

import (
	"math/rand/v2"
	"net/http"
	"strconv"

	"github.com/uwaserver/uwas/internal/config"
	"github.com/uwaserver/uwas/internal/logger"
	"github.com/uwaserver/uwas/internal/router"
)

// CanaryRouter decides whether a request should be routed to the canary
// upstream pool or the primary pool.
type CanaryRouter struct {
	canaryPool    *UpstreamPool
	canaryBalance Balancer
	logger        *logger.Logger
}

// NewCanaryRouter creates a CanaryRouter from canary config.
func NewCanaryRouter(cfg config.CanaryConfig, algorithm string, log *logger.Logger) *CanaryRouter {
	upstreams := make([]UpstreamConfig, len(cfg.Upstreams))
	for i, u := range cfg.Upstreams {
		upstreams[i] = UpstreamConfig{
			Address: u.Address,
			Weight:  u.Weight,
		}
	}
	return &CanaryRouter{
		canaryPool:    NewUpstreamPool(upstreams),
		canaryBalance: NewBalancer(algorithm),
		logger:        log,
	}
}

// IsCanary determines whether the given request should go to the canary pool.
func (cr *CanaryRouter) IsCanary(r *http.Request, cfg config.CanaryConfig) bool {
	canary, _ := cr.Route(r, cfg)
	return canary
}

// Route decides like IsCanary and returns the stickiness cookie value a visitor
// drawn for the primary pool must be given, or "" when none is due.
//
// The cookie holds "true" for a canary visitor, or the number (0-99) a primary
// visitor drew. Without the latter every primary visitor was drawn again on each
// request until the canary had nearly all of them (F73450). Comparing the number
// with the current weight moves the right share over when the weight is raised.
func (cr *CanaryRouter) Route(r *http.Request, cfg config.CanaryConfig) (canary bool, sticky string) {
	if !cfg.Enabled {
		return false, ""
	}
	weight := cfg.Weight
	if c, err := r.Cookie(canaryCookieName(cfg)); err == nil {
		if c.Value == "true" {
			return true, ""
		}
		n, err := strconv.Atoi(c.Value)
		return err == nil && n >= 0 && n < weight, ""
	}
	if weight <= 0 {
		return false, ""
	}
	if weight >= 100 {
		return true, ""
	}
	n := rand.IntN(100)
	if n < weight {
		return true, ""
	}
	return false, strconv.Itoa(n)
}

func canaryCookieName(cfg config.CanaryConfig) string {
	if cfg.Cookie != "" {
		return cfg.Cookie
	}
	return "X-Canary"
}

// SetCanaryCookie queues the stickiness cookie on the response.
func SetCanaryCookie(w http.ResponseWriter, r *http.Request, cfg config.CanaryConfig, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     canaryCookieName(cfg),
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
	})
}

// Serve routes a canary request to the canary upstream pool and sets
// appropriate headers and stickiness cookie. It returns false (writing nothing)
// when no canary backend is healthy, so the caller can fall back to the primary
// pool instead of returning an empty response to the client.
func (cr *CanaryRouter) Serve(ctx *router.RequestContext, domain *config.Domain, handler *Handler) bool {
	cfg := domain.Proxy.Canary

	backends := cr.canaryPool.Healthy()
	if len(backends) == 0 {
		// No healthy canary backend — signal the caller to use the primary pool.
		cr.logger.Warn("no healthy canary backends, falling back to primary")
		return false
	}

	// Set stickiness cookie
	SetCanaryCookie(ctx.Response, ctx.Request, cfg, "true")

	// Set canary header on response
	ctx.Response.Header().Set("X-Canary", "true")

	handler.serveWithPool(ctx, domain, cr.canaryPool, cr.canaryBalance)
	return true
}

// CanaryPool returns the canary upstream pool.
func (cr *CanaryRouter) CanaryPool() *UpstreamPool {
	return cr.canaryPool
}

// serveWithPool proxies to a specific pool (used by canary routing).
func (h *Handler) serveWithPool(ctx *router.RequestContext, domain *config.Domain, pool *UpstreamPool, balancer Balancer) {
	h.Serve(ctx, domain, pool, balancer)
}
