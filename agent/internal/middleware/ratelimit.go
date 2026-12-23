package middleware

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ipRecord holds the request timestamps for a single IP address.
type ipRecord struct {
	mu         sync.Mutex
	timestamps []time.Time
}

var (
	rateLimitStore sync.Map  // map[string]*ipRecord
	cleanupOnce    sync.Once // ensures only one cleanup goroutine is started
)

// startCleanup launches a background goroutine that removes stale IP entries
// from the rate limit store every 5 minutes.
func startCleanup(window time.Duration) {
	cleanupOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				now := time.Now()
				rateLimitStore.Range(func(key, value any) bool {
					rec, ok := value.(*ipRecord)
					if !ok {
						rateLimitStore.Delete(key)
						return true
					}
					rec.mu.Lock()
					// Remove the entry entirely if all timestamps are expired.
					allExpired := true
					for _, ts := range rec.timestamps {
						if now.Sub(ts) < window {
							allExpired = false
							break
						}
					}
					rec.mu.Unlock()
					if allExpired {
						rateLimitStore.Delete(key)
					}
					return true
				})
			}
		}()
	})
}

// extractIP returns the client address with no proxy trusted: the peer's
// own address. X-Forwarded-For is ignored, so a caller can't pick its own
// rate-limit bucket.
func extractIP(r *http.Request) string { return ClientIP(r, nil) }

// ClientIP returns the address of the caller. X-Forwarded-For counts only
// when the peer is one of the trusted proxies; then the list is read from
// the right, past every trusted hop, and the first untrusted address is
// the client. Entries a client wrote itself, to the left, are never used.
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if !isTrusted(peer, trusted) {
		return peer.String()
	}
	hops := r.Header.Values("X-Forwarded-For")
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		parts := strings.Split(hops[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			a, err := netip.ParseAddr(strings.TrimSpace(parts[j]))
			if err != nil {
				// Not an address: keep the last hop we could read.
				return client.String()
			}
			client = a.Unmap()
			if !isTrusted(client, trusted) {
				return client.String()
			}
		}
	}
	return client.String()
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// RateLimit returns a middleware that enforces a per-IP sliding window rate limit,
// keyed on ClientIP with the trusted proxies given.
// If requestsPerMinute is <= 0 the middleware is a no-op (rate limiting disabled).
func RateLimit(requestsPerMinute int, trusted ...netip.Prefix) Middleware {
	return func(next http.Handler) http.Handler {
		// Disabled — pass through.
		if requestsPerMinute <= 0 {
			return next
		}

		window := time.Minute
		startCleanup(window)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := ClientIP(r, trusted)
			now := time.Now()
			cutoff := now.Add(-window)

			// Load or create the record for this IP.
			val, _ := rateLimitStore.LoadOrStore(ip, &ipRecord{})
			rec, ok := val.(*ipRecord)
			if !ok {
				rateLimitStore.Delete(ip)
				next.ServeHTTP(w, r)
				return
			}

			rec.mu.Lock()

			// Prune timestamps outside the sliding window.
			valid := rec.timestamps[:0]
			for _, ts := range rec.timestamps {
				if ts.After(cutoff) {
					valid = append(valid, ts)
				}
			}
			rec.timestamps = valid

			if len(rec.timestamps) >= requestsPerMinute {
				// Calculate Retry-After as seconds until the oldest entry expires.
				oldest := rec.timestamps[0]
				retryAfter := oldest.Add(window).Sub(now)
				rec.mu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
				w.WriteHeader(http.StatusTooManyRequests)
				json.NewEncoder(w).Encode(map[string]string{
					"error": "rate limit exceeded",
				})
				return
			}

			rec.timestamps = append(rec.timestamps, now)
			rec.mu.Unlock()

			next.ServeHTTP(w, r)
		})
	}
}
