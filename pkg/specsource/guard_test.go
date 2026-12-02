package specsource

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIsPublicIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8":              true,
		"203.0.114.1":          true,
		"2606:4700:4700::1111": true,
		"::ffff:8.8.8.8":       true,
		"64:ff9b::808:808":     true, // NAT64 for 8.8.8.8

		"0.0.0.0":            false,
		"0.1.2.3":            false,
		"::":                 false,
		"127.0.0.1":          false,
		"127.9.9.9":          false,
		"::1":                false,
		"::ffff:127.0.0.1":   false,
		"::127.0.0.1":        false, // deprecated IPv4-compatible form
		"10.0.0.1":           false,
		"172.16.0.1":         false,
		"192.168.1.1":        false,
		"fd00::1":            false,
		"169.254.169.254":    false,
		"fe80::1":            false,
		"fec0::1":            false,
		"100.64.0.1":         false,
		"100.127.255.254":    false,
		"192.0.0.1":          false,
		"192.0.2.1":          false,
		"198.18.0.1":         false,
		"198.19.255.255":     false,
		"224.0.0.1":          false,
		"240.0.0.1":          false,
		"255.255.255.255":    false,
		"ff02::1":            false,
		"64:ff9b::7f00:1":    false, // NAT64 for 127.0.0.1
		"64:ff9b::a9fe:a9fe": false, // NAT64 for 169.254.169.254
		"64:ff9b:1::1":       false, // local-use NAT64
		"2001::1":            false, // Teredo
		"2001:db8::1":        false,
		"2002:7f00:1::":      false, // 6to4 for 127.0.0.1
		"100::1":             false,
	} {
		if got := isPublicIP(net.ParseIP(addr)); got != want {
			t.Errorf("isPublicIP(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestFetchURL_BlocksNonPublicHosts(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "[::]", "127.0.0.1", "[::1]", "localhost", "100.64.0.1", "[64:ff9b::7f00:1]"} {
		_, _, err := FetchURL(context.Background(), "https://"+host+":1/spec.yaml", Options{})
		if err == nil || !strings.Contains(err.Error(), "SSRF guard") {
			t.Errorf("%s: error = %v, want an SSRF guard refusal", host, err)
		}
	}
}

func TestGuard_CheckHost(t *testing.T) {
	g := newGuard(Options{}.withDefaults())
	ctx := context.Background()
	for _, tc := range []struct {
		host         string
		allowPrivate bool
		wantErr      string
	}{
		{host: "", wantErr: "no host"},
		{host: "127.0.0.1", allowPrivate: true},
		{host: "10.0.0.1", wantErr: "SSRF guard"},
		{host: "8.8.8.8"},
		{host: "localhost", wantErr: "SSRF guard"},
		{host: "nonexistent.invalid", wantErr: "failed to resolve"},
		{host: "nonexistent.invalid", allowPrivate: true, wantErr: "failed to resolve"},
	} {
		err := g.checkHost(ctx, "spec URL", &url.URL{Scheme: "https", Host: tc.host}, tc.allowPrivate)
		if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("checkHost(%q, %v) = %v, want error containing %q", tc.host, tc.allowPrivate, err, tc.wantErr)
		}
	}
}

// The fetch must dial exactly the IPs the guard validated, so a DNS answer that
// changes after validation cannot redirect the connection.
func TestGuard_DialContextUsesPinnedIPs(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close() //nolint:errcheck // test listener
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split address: %v", err)
	}

	g := newGuard(Options{}.withDefaults())
	ctx := context.Background()
	// The name does not resolve, so only the pinned IP can make this succeed.
	g.record("Pinned.invalid", []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}})
	conn, err := g.dialContext(ctx, "tcp", "pinned.invalid:"+port)
	if err != nil {
		t.Fatalf("dial of a pinned host: %v", err)
	}
	_ = conn.Close() //nolint:errcheck // test connection

	if _, err := g.dialContext(ctx, "tcp", "localhost:"+port); err == nil || !strings.Contains(err.Error(), "unvalidated") {
		t.Errorf("dial of an unvalidated host = %v, want a refusal", err)
	}
	if _, err := g.dialContext(ctx, "tcp", "localhost"); err == nil {
		t.Error("expected an error for an address without a port")
	}
}

func TestGuard_ConcurrentUse(t *testing.T) {
	g := newGuard(Options{}.withDefaults())
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }() //nolint:errcheck // nothing depends on it
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Each dial needs the host that was recorded just before, whatever the
	// others do. The race detector checks the rest.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			host := fmt.Sprintf("pinned%d.invalid", i)
			g.record(host, []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}})
			conn, err := g.dialContext(t.Context(), "tcp", net.JoinHostPort(host, port))
			if err != nil {
				t.Errorf("dial of %s: %v", host, err)
				return
			}
			_ = conn.Close() //nolint:errcheck // test connection
		}()
	}
	wg.Wait()
}

func TestFetchURL_TimeoutCoversDNSAndAuth(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)

	t.Setenv("EIDOS_TEST_CID", "id")
	t.Setenv("EIDOS_TEST_CSECRET", "secret")
	opts := testFetchOptions()
	opts.Timeout = 100 * time.Millisecond
	opts.Auth = &Auth{Scheme: "oauth2-client-credentials", TokenURL: srv.URL, ClientIDEnv: "EIDOS_TEST_CID", ClientSecretEnv: "EIDOS_TEST_CSECRET"}
	start := time.Now()
	if _, _, err := FetchURL(context.Background(), srv.URL, opts); err == nil {
		t.Fatal("expected the stalled token request to time out")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the fetch took %v, want about 100ms", elapsed)
	}
}

// A proxy is dialed by name and resolves the spec host itself.
func TestFetchURL_ThroughProxyNamedByHost(t *testing.T) {
	var requested string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.String()
		_, _ = fmt.Fprint(w, sampleSpec) //nolint:errcheck // test handler
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(strings.Replace(proxy.URL, "127.0.0.1", "localhost", 1))
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	opts := Options{AllowHTTP: true, proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil }}

	// The .invalid name cannot be resolved locally, as on a network where only
	// the proxy has public DNS.
	const spec = "http://vendor.invalid/spec.yaml"
	if _, _, err := FetchURL(context.Background(), spec, opts); err != nil {
		t.Fatalf("FetchURL through the proxy: %v", err)
	}
	if requested != spec {
		t.Errorf("the proxy was asked for %q, want %q", requested, spec)
	}

	// The proxy exemption covers the proxy only, not what it is asked for.
	requested = ""
	for _, u := range []string{"http://127.0.0.1/spec.yaml", "http://localhost/spec.yaml", "http://0.0.0.0/"} {
		if _, _, err := FetchURL(context.Background(), u, opts); err == nil || !strings.Contains(err.Error(), "SSRF guard") {
			t.Errorf("%s through the proxy: error = %v, want an SSRF guard refusal", u, err)
		}
	}
	if requested != "" {
		t.Errorf("the proxy was asked for the blocked URL %q", requested)
	}

	opts.proxy = func(*http.Request) (*url.URL, error) { return nil, errors.New("bad proxy setting") }
	if _, _, err := FetchURL(context.Background(), "http://8.8.8.8/", opts); err == nil || !strings.Contains(err.Error(), "bad proxy setting") {
		t.Errorf("error = %v, want the proxy configuration error", err)
	}
}
