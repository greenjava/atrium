package httpapi

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RateLimiter is a fixed-window per-key limiter.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	now     func() time.Time
	buckets map[string]*rateBucket
}

type rateBucket struct {
	start time.Time
	count int
}

// NewRateLimiter returns a limiter allowing limit requests per window.
// A non-positive limit disables limiting.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit: limit, window: window, now: time.Now, buckets: map[string]*rateBucket{},
	}
}

// Allow reports whether key has remaining quota and consumes one hit.
func (l *RateLimiter) Allow(key string) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok || now.Sub(b.start) >= l.window {
		l.buckets[key] = &rateBucket{start: now, count: 1}
		if len(l.buckets) > 10_000 {
			for k, v := range l.buckets {
				if now.Sub(v.start) >= l.window {
					delete(l.buckets, k)
				}
			}
		}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	return true
}

// RateLimitMiddleware limits requests based on a key derived from the client
// address (optionally trusting the first X-Forwarded-For value).
func RateLimitMiddleware(limiter *RateLimiter, trustProxy bool, next http.Handler) http.Handler {
	if limiter == nil || limiter.limit <= 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if shouldRateLimit(r) {
			key := clientIP(r, trustProxy)
			if !limiter.Allow(key) {
				w.Header().Set("Retry-After", strconv.Itoa(int(limiter.window.Seconds())))
				WriteError(w, http.StatusTooManyRequests, "rate_limited", "Too many requests, try again later", nil)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// shouldRateLimit protects credential and token endpoints while leaving
// session lookups and static metadata unthrottled.
func shouldRateLimit(r *http.Request) bool {
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/v1/auth/oidc/") {
		return true
	}
	if r.Method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/v1/auth/login",
		"/api/v1/auth/register",
		"/api/v1/auth/password/forgot",
		"/api/v1/auth/password/reset",
		"/api/v1/auth/mfa/verify":
		return true
	default:
		return false
	}
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first := strings.TrimSpace(strings.Split(forwarded, ",")[0])
			if first != "" {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
