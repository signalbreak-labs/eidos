package specsource

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
)

// nonPublicPrefixes lists the special-purpose address blocks (IANA registries)
// that netip's own predicates do not cover. None of them is a place a public
// spec is served from, and several lead to local or internal services.
var nonPublicPrefixes = mustParsePrefixes(
	"0.0.0.0/8",       // this network; 0.0.0.0 connects to the local host
	"100.64.0.0/10",   // carrier-grade NAT, also used by overlays and cloud metadata
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"192.88.99.0/24",  // 6to4 relay anycast (deprecated)
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"240.0.0.0/4",     // reserved, and the broadcast address
	"2001::/23",       // IETF protocol assignments, including Teredo
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4, which embeds an arbitrary IPv4 address
	"3fff::/20",       // documentation
)

var (
	// globalUnicastV6 is the only IPv6 block that holds public addresses.
	globalUnicastV6 = netip.MustParsePrefix("2000::/3")
	// nat64Prefix embeds an IPv4 address in its last four bytes. Resolvers on
	// IPv6-only networks return such addresses for public IPv4 hosts, so the
	// embedded address decides.
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
)

func mustParsePrefixes(prefixes ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(prefixes))
	for i, p := range prefixes {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// isPublicIP reports whether ip is an ordinary public unicast address. It is an
// allow rule rather than a list of known-bad ranges: anything that is not
// clearly on the public internet is refused.
func isPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if nat64Prefix.Contains(addr) {
		raw := addr.As16()
		addr = netip.AddrFrom4([4]byte(raw[12:16]))
	}
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	if addr.Is6() && !globalUnicastV6.Contains(addr) {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// guard makes the HTTP requests of one fetch. It validates every host before
// it is contacted, and pins each connection to exactly the IPs it validated, so
// a DNS rebind after validation cannot redirect the dial to an internal
// address.
type guard struct {
	opts   Options
	dialer *net.Dialer

	mu sync.Mutex
	// ips holds the validated IPs of each lowercased hostname. Literal IPs need
	// no pinning and are dialed directly.
	ips map[string][]net.IP
	// proxies holds the lowercased hostnames of the proxies in use. They come
	// from the operator's environment, not from the URL, so they are exempt
	// from the host policy (a proxy usually has a private address).
	proxies map[string]bool
}

func newGuard(opts Options) *guard {
	return &guard{
		opts:    opts,
		dialer:  &net.Dialer{Timeout: opts.Timeout},
		ips:     map[string][]net.IP{},
		proxies: map[string]bool{},
	}
}

// client returns an HTTP client whose connections go through the guard.
func (g *guard) client(checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	return &http.Client{
		Timeout: g.opts.Timeout,
		Transport: &http.Transport{
			Proxy:               g.proxyFor,
			DialContext:         g.dialContext,
			TLSHandshakeTimeout: g.opts.Timeout,
			MaxIdleConns:        1,
			DisableKeepAlives:   true, // one-shot fetch; no connection reuse
		},
		CheckRedirect: checkRedirect,
	}
}

// proxyFor selects the proxy for req and lets the transport dial it.
func (g *guard) proxyFor(req *http.Request) (*url.URL, error) {
	proxy, err := g.opts.proxy(req)
	if err != nil || proxy == nil {
		return nil, err
	}
	g.mu.Lock()
	g.proxies[strings.ToLower(proxy.Hostname())] = true
	g.mu.Unlock()
	return proxy, nil
}

// checkURL enforces the scheme and host policy on u before it is requested.
// allowPrivate relaxes the host policy (an operator escape hatch for a local
// mock server); it is never set for redirect targets, since a redirect is the
// classic way to reach an internal address.
func (g *guard) checkURL(ctx context.Context, what string, u *url.URL, allowPrivate bool) error {
	if u.User != nil {
		return fmt.Errorf("%s must not embed credentials; use the spec.auth settings (or the --spec-auth-* flags), or download the spec and use a local file", what)
	}
	scheme := strings.ToLower(u.Scheme)
	if allowed := scheme == "https" || (scheme == "http" && g.opts.AllowHTTP); !allowed {
		return fmt.Errorf("%s scheme %q is not allowed: https is required (to permit http, use --spec-allow-http on the command line or set EIDOS_SPEC_ALLOW_HTTP=1; or download the spec and use a local file)", what, u.Scheme)
	}
	return g.checkHost(ctx, what, u, allowPrivate)
}

// checkHost rejects a host that is, or resolves to, a non-public address, and
// records the validated IPs for dialContext.
func (g *guard) checkHost(ctx context.Context, what string, u *url.URL, allowPrivate bool) error {
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%s has no host", what)
	}
	if ip := net.ParseIP(host); ip != nil {
		if !allowPrivate && !g.opts.isPublic(ip) {
			return blockedHostError(what, host, "is", ip)
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		// Behind a proxy, the proxy resolves the host, and a network that
		// requires a proxy often has no public DNS at all.
		if proxy, proxyErr := g.opts.proxy(&http.Request{URL: u}); proxyErr == nil && proxy != nil && ctx.Err() == nil {
			return nil
		}
		return fmt.Errorf("failed to resolve %s host %q: %w", what, host, err)
	}
	if !allowPrivate {
		for _, ip := range ips {
			if !g.opts.isPublic(ip.IP) {
				return blockedHostError(what, host, "resolves to", ip.IP)
			}
		}
	}
	g.record(host, ips)
	return nil
}

func blockedHostError(what, host, verb string, ip net.IP) error {
	return fmt.Errorf("%s host %q %s the private, local or otherwise non-public IP %s, which is blocked (SSRF guard); set EIDOS_SPEC_ALLOW_PRIVATE=1 for a local server, or download the spec and use a local file", what, host, verb, ip)
}

// record pins host to ips. It stores a fresh slice because dialContext reads
// the recorded one without holding the lock.
func (g *guard) record(host string, ips []net.IPAddr) {
	rec := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		rec = append(rec, ip.IP)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ips[strings.ToLower(host)] = rec
}

// dialContext dials addr, substituting a pinned validated IP for a hostname so
// no fresh DNS resolution happens at connect time. A hostname that is neither
// validated nor a configured proxy is refused.
func (g *guard) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	key := strings.ToLower(host)
	g.mu.Lock()
	ips, pinned := g.ips[key]
	isProxy := g.proxies[key]
	g.mu.Unlock()
	switch {
	case net.ParseIP(host) != nil, !pinned && isProxy:
		return g.dialer.DialContext(ctx, network, addr)
	case !pinned:
		return nil, fmt.Errorf("refusing to dial unvalidated host %q (SSRF guard)", host)
	}
	lastErr := errors.New("the host has no addresses")
	for _, ip := range ips {
		conn, err := g.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
