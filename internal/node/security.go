package node

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Auth rejects requests that do not carry the shared token. The token travels
// in a header rather than a query string so it never lands in proxy or
// browser history logs.
type Auth struct {
	token    string
	cidrs    []*net.IPNet
	ips      []net.IP
	hosts    []string
	mu       sync.Mutex
	limiter  *rateWindow
	failures map[string]int
}

func newAuth(c *Config) (*Auth, error) {
	a := &Auth{token: c.Token, hosts: c.AllowedHosts, failures: map[string]int{}}
	for _, raw := range c.AllowCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !strings.Contains(raw, "/") {
			ip := net.ParseIP(raw)
			if ip == nil {
				return nil, fmt.Errorf("bad --allow-ips entry %q: not an IP or CIDR", raw)
			}
			a.ips = append(a.ips, ip)
			continue
		}
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			return nil, fmt.Errorf("bad --allow-ips entry %q: %w", raw, err)
		}
		a.cidrs = append(a.cidrs, network)
	}
	if c.RPS > 0 {
		a.limiter = newRateWindow(c.RPS)
	}
	return a, nil
}

// Middleware wraps a handler with token, source-address and rate checks.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if !a.ipAllowed(ip) {
			a.reject(w, r, http.StatusForbidden, "source address "+ip.String()+" is not in --allow-ips")
			return
		}
		// Checked here rather than left to the MCP server's own host guard: that
		// one answers without reading the request body, so a POST that fails on
		// Host comes back as a reset connection instead of a 403 the agent can
		// read. Same lesson as 0.1.2.
		if len(a.hosts) > 0 && !hostAllowed(r.Host, a.hosts) {
			a.reject(w, r, http.StatusForbidden,
				"Host "+r.Host+" is not in --allowed-hosts（被 DNS 重绑定，或你换了地址访问这台节点）")
			return
		}
		if a.limiter != nil && !a.limiter.allow(ip) {
			a.reject(w, r, http.StatusTooManyRequests, "rate limit exceeded, slow down")
			return
		}
		if a.token != "" && !a.tokenMatches(r) {
			a.noteFailure(ip)
			a.reject(w, r, http.StatusUnauthorized, "missing or invalid token; send it as 'Authorization: Bearer <token>'")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Auth) tokenMatches(r *http.Request) bool {
	provided := bearerToken(r)
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(a.token)) == 1
}

func bearerToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if tok := parseBearer(h); tok != "" {
			return tok
		}
	}
	return r.Header.Get("X-MCP-Token")
}

// parseBearer pulls the credential out of an Authorization header value,
// ignoring other schemes.
func parseBearer(header string) string {
	scheme, rest, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "bearer") {
		return ""
	}
	return strings.TrimSpace(rest)
}

func (a *Auth) ipAllowed(ip net.IP) bool {
	if len(a.cidrs) == 0 {
		return true
	}
	for _, n := range a.cidrs {
		if n.Contains(ip) {
			return true
		}
	}
	for _, single := range a.ips {
		if single.Equal(ip) {
			return true
		}
	}
	return false
}

func (a *Auth) noteFailure(ip net.IP) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failures[ip.String()]++
}

func (a *Auth) reject(w http.ResponseWriter, r *http.Request, code int, msg string) {
	// Read a slice of the body before answering. Returning with unread bytes
	// makes Go's server abort the connection (RST), and a client that has not
	// read the status line yet sees "connection reset" instead of the 401/403
	// it needs to tell auth failure from network failure.
	discardBody(r)
	// The detail text is Chinese and JSON is UTF-8 by RFC 8259. Saying so in the header is what
	// lets a client that picks its decoding from Content-Type stop guessing - the sentence that
	// names the failing gate is the one piece of this response nobody can afford to misread.
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprintf(w, `{"error":%q,"detail":"%s"}`, http.StatusText(code), escapeJSON(msg))
}

func escapeJSON(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func clientIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip
	}
	return net.IPv4zero
}

// rateWindow is a fixed-window per-address limiter. Crude on purpose: the goal
// is to stop a runaway agent loop from hammering capture, not fair scheduling.
type rateWindow struct {
	mu      sync.Mutex
	limit   int
	started time.Time
	count   map[string]int
}

func newRateWindow(rps int) *rateWindow {
	return &rateWindow{limit: rps, started: time.Now(), count: map[string]int{}}
}

func (r *rateWindow) allow(ip net.IP) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.started) >= time.Second {
		r.count = map[string]int{}
		r.started = time.Now()
	}
	key := ip.String()
	r.count[key]++
	return r.count[key] <= r.limit
}

// GenerateToken produces a URL-safe secret for operators who want one without
// reaching for another tool.
func GenerateToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
