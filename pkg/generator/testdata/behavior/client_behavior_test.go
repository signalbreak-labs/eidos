// Package client: this file is copied into generated providers by the tests in
// pkg/generator. It checks the generated client against real HTTP servers.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func noWait(int) time.Duration { return 0 }

// do sends a request with c and returns the status code.
func do(t *testing.T, c *Client, method, path string, body io.Reader) (int, error) {
	t.Helper()
	req, err := c.NewRequest(context.Background(), method, path, body)
	if err != nil {
		return 0, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, err
}

func TestBehavior_RetriesByMethod(t *testing.T) {
	tests := []struct {
		method     string
		status     int
		retryAfter string
		want       int64
	}{
		{http.MethodGet, 502, "", 3},
		{http.MethodPut, 500, "", 3},
		{http.MethodDelete, 503, "", 3},
		{http.MethodPost, 500, "", 1},
		{http.MethodPost, 502, "0", 1},
		{http.MethodPost, 503, "", 1},
		{http.MethodPost, 503, "0", 3},
		{http.MethodPost, 429, "0", 3},
		{http.MethodPatch, 504, "", 1},
	}
	for _, tc := range tests {
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			if tc.retryAfter != "" {
				w.Header().Set("Retry-After", tc.retryAfter)
			}
			w.WriteHeader(tc.status)
		}))
		c := New(WithBaseURL(srv.URL), WithRetry(2, DefaultRetryPolicy, noWait))
		if status, err := do(t, c, tc.method, "/", strings.NewReader("{}")); err != nil || status != tc.status {
			t.Errorf("%s -> %d: status %d, error %v", tc.method, tc.status, status, err)
		}
		if got := calls.Load(); got != tc.want {
			t.Errorf("%s -> %d with Retry-After %q: sent %d times, want %d", tc.method, tc.status, tc.retryAfter, got, tc.want)
		}
		srv.Close()
	}
}

// TestBehavior_PostConnectionFailures tells apart a connection that was never
// made, which is safe to retry, from one lost after the request was sent.
func TestBehavior_PostConnectionFailures(t *testing.T) {
	var processed, dials atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		processed.Add(1)
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(2, DefaultRetryPolicy, noWait))
	if _, err := do(t, c, http.MethodPost, "/", strings.NewReader("{}")); err == nil {
		t.Error("a lost connection should be an error")
	}
	if got := processed.Load(); got != 1 {
		t.Errorf("the API processed the POST %d times, want 1", got)
	}

	refusing := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}}}
	c = New(WithBaseURL(srv.URL), WithHTTPClient(refusing), WithRetry(2, DefaultRetryPolicy, noWait))
	if _, err := do(t, c, http.MethodPost, "/", strings.NewReader("{}")); err == nil {
		t.Error("a refused connection should be an error")
	}
	if got := dials.Load(); got != 3 {
		t.Errorf("tried to connect %d times, want 3", got)
	}
}

func TestBehavior_WaitsForRetryAfter(t *testing.T) {
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if times = append(times, time.Now()); len(times) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(1, DefaultRetryPolicy, noWait))
	if status, err := do(t, c, http.MethodPost, "/", nil); err != nil || status != http.StatusOK {
		t.Fatalf("status %d, error %v", status, err)
	}
	if waited := times[1].Sub(times[0]); waited < 900*time.Millisecond {
		t.Errorf("waited %s, want 1s", waited)
	}
}

func TestBehavior_PermanentErrorsFailAtOnce(t *testing.T) {
	var connections atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = nil
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(3, DefaultRetryPolicy, noWait))
	if _, err := do(t, c, http.MethodGet, "/", nil); err == nil {
		t.Error("an untrusted certificate should be an error")
	}
	if got := connections.Load(); got != 1 {
		t.Errorf("connected %d times, want 1", got)
	}
}

// withCredentials configures every kind of static credential.
func withCredentials() ClientOption {
	return WithInterceptors(
		APIKeyAuth("header-secret", "header", "X-Auth-Token"),
		APIKeyAuth("query-secret", "query", "api_key"),
		APIKeyAuth("cookie-secret", "cookie", "session"),
		BearerAuth("bearer-secret"),
	)
}

// leaks returns the secrets from withCredentials that r contains.
func leaks(r *http.Request) string {
	var all strings.Builder
	all.WriteString(r.URL.String())
	for name, values := range r.Header {
		all.WriteString("\n" + name + ": " + strings.Join(values, " "))
	}
	body, _ := io.ReadAll(r.Body)
	all.Write(body)
	if strings.Contains(all.String(), "secret") {
		return all.String()
	}
	return ""
}

func TestBehavior_RedirectsDropCredentials(t *testing.T) {
	// The same server under another name and another server on another port
	// are both other origins.
	var base string
	var targetLeak, returnLeak, sameOriginLeak string
	var reached atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		targetLeak = leaks(r)
		if r.URL.Path == "/back" {
			http.Redirect(w, r, base+"/returned", http.StatusFound)
		}
	}))
	t.Cleanup(other.Close)
	mux := http.NewServeMux()
	mux.HandleFunc("/port", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	})
	mux.HandleFunc("/host", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1), http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/bounce", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/back", http.StatusFound)
	})
	mux.HandleFunc("/returned", func(_ http.ResponseWriter, r *http.Request) { returnLeak = leaks(r) })
	mux.HandleFunc("/inside", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/landing", func(_ http.ResponseWriter, r *http.Request) { sameOriginLeak = leaks(r) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	base = srv.URL

	c := New(WithBaseURL(srv.URL), withCredentials(), WithRetry(2, DefaultRetryPolicy, noWait))
	for _, path := range []string{"/port", "/host", "/bounce"} {
		targetLeak, returnLeak = "", ""
		if _, err := do(t, c, http.MethodGet, path, nil); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if targetLeak != "" {
			t.Errorf("%s: another origin received credentials:\n%s", path, targetLeak)
		}
		if returnLeak != "" {
			t.Errorf("%s: credentials were sent again after returning from another origin:\n%s", path, returnLeak)
		}
	}

	reached.Store(0)
	_, err := do(t, c, http.MethodPut, "/host", strings.NewReader("body-secret"))
	if err == nil || reached.Load() != 0 {
		t.Errorf("a redirect of a request body to another origin should be refused: error %v, %d requests", err, reached.Load())
	}

	if _, err := do(t, c, http.MethodPut, "/inside", strings.NewReader("x")); err != nil {
		t.Error(err)
	}
	for _, want := range []string{"header-secret", "bearer-secret", "cookie-secret"} {
		if !strings.Contains(sameOriginLeak, want) {
			t.Errorf("a redirect within the API's origin lost %s", want)
		}
	}
}

func TestBehavior_RedirectLoopIsBounded(t *testing.T) {
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(3, DefaultRetryPolicy, noWait))
	if _, err := do(t, c, http.MethodGet, "/", nil); err == nil {
		t.Error("expected an error")
	}
	if got := calls.Load(); got != maxRedirects {
		t.Errorf("sent %d requests, want %d", got, maxRedirects)
	}
}

func TestBehavior_HTTPClientIsNotModified(t *testing.T) {
	shared := &http.Client{}
	New(WithHTTPClient(shared), WithTLSSkipVerify(true), WithLogging(LoggingConfig{LogFile: filepath.Join(t.TempDir(), "log")}))
	if shared.Transport != nil || shared.CheckRedirect != nil {
		t.Error("New modified the caller's http.Client")
	}
}

func listThings(c *Client, pagination Pagination) ([][]byte, error) {
	return c.ListAllPages(context.Background(), url.Values{"q": {"1"}}, func(ctx context.Context) (*http.Request, error) {
		return c.NewRequest(ctx, http.MethodGet, "/v1/things", nil)
	}, pagination)
}

func TestBehavior_LinkPagination(t *testing.T) {
	link := Pagination{Style: PaginationStyleLinkHeader, NextLinkRel: "next"}
	var links []string
	var received []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = append(received, r.Clone(context.Background()))
		if n := len(received); n <= len(links) {
			w.Header().Set("Link", links[n-1])
		}
		_, _ = w.Write([]byte("[1]"))
	}))
	t.Cleanup(srv.Close)
	stolen := ""
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		stolen = "contacted\n" + leaks(r)
	}))
	t.Cleanup(other.Close)
	c := New(WithBaseURL(srv.URL), withCredentials(), WithRetry(2, DefaultRetryPolicy, noWait))

	links = []string{
		"<?page=2>; title=\"a, b; c\"; rel=\"last next\"",
		"<" + srv.URL + "/v1/things?page=3&api_key=stale>; rel=next, </first>; rel=first",
		"</first>; rel=\"first\"",
	}
	pages, err := listThings(c, link)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("read %d pages, want 3", len(pages))
	}
	for i, want := range []string{"", "2", "3"} {
		r := received[i]
		if got := r.URL.Query(); got.Get("page") != want || strings.Join(got["api_key"], ",") != "query-secret" {
			t.Errorf("page %d: query = %s, want page %q and the configured API key once", i+1, r.URL.RawQuery, want)
		}
		if r.URL.Path != "/v1/things" || r.Header.Get("X-Auth-Token") != "header-secret" {
			t.Errorf("page %d: path = %s, X-Auth-Token = %q", i+1, r.URL.Path, r.Header.Get("X-Auth-Token"))
		}
	}

	for _, target := range []string{other.URL + "/steal", "//" + strings.TrimPrefix(other.URL, "http://"), "ftp://127.0.0.1/", "http://%zz"} {
		received, links = nil, []string{"<" + target + ">; rel=\"next\""}
		if _, err := listThings(c, link); err == nil || stolen != "" {
			t.Errorf("%s: error = %v, other origin: %q; want it refused", target, err, stolen)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("the error contains a credential: %v", err)
		}
	}

	received, links = nil, []string{"</v1/things?a=1>; rel=next", "</v1/things?a=2>; rel=next", "</v1/things?a=1>; rel=next"}
	if _, err := listThings(c, link); err == nil {
		t.Error("a loop of links should be an error")
	}
}

// TestBehavior_LinkSchemeUpgrade checks the links of an API that does not know
// it is behind a TLS proxy.
func TestBehavior_LinkSchemeUpgrade(t *testing.T) {
	for link, want := range map[string]string{
		"http://api.test/things?page=2":       "https://api.test/things?page=2",
		"http://api.test:80/things?page=2":    "https://api.test/things?page=2",
		"http://api.test:8080/things?page=2":  "",
		"http://evil.test/things?page=2":      "",
		"https://api.test:443/things?page=2":  "https://api.test:443/things?page=2",
		"https://api.test.evil.test/?page=2":  "",
		"https://api.test@evil.test/?page=2":  "",
		"https://api.test:444/things?page=2#": "",
	} {
		w, err := newPageWalker(nil, Pagination{}, "https://api.test")
		if err != nil {
			t.Fatal(err)
		}
		current, err := http.NewRequest(http.MethodGet, "https://api.test/things", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = w.follow(&http.Response{Request: current}, link)
		got := ""
		if err == nil {
			got = w.next.String()
		}
		if got != want {
			t.Errorf("%s: next page = %q (error %v), want %q", link, got, err, want)
		}
	}
}

func TestBehavior_PaginationKeepsQueryCredentials(t *testing.T) {
	for _, pagination := range []Pagination{
		{},
		{Style: PaginationStyleOffset, ItemsField: "items", PageParam: "page", PageStart: 1},
		{Style: PaginationStyleCursor, ItemsField: "items", CursorField: "next", CursorParam: "cursor"},
	} {
		var queries []url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			queries = append(queries, r.URL.Query())
			if len(queries) == 1 {
				_, _ = w.Write([]byte(`{"items":[1],"next":"abc"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[],"next":""}`))
		}))
		c := New(WithBaseURL(srv.URL), withCredentials())
		if _, err := listThings(c, pagination); err != nil {
			t.Errorf("%q: %v", pagination.Style, err)
		}
		for _, query := range queries {
			if query.Get("api_key") != "query-secret" || query.Get("q") != "1" {
				t.Errorf("%q: query = %v, want the API key and q", pagination.Style, query)
			}
		}
		if want := map[PaginationStyle]int{"": 1}[pagination.Style]; want != 0 && len(queries) != want {
			t.Errorf("%q: sent %d requests, want %d", pagination.Style, len(queries), want)
		} else if want == 0 && len(queries) != 2 {
			t.Errorf("%q: sent %d requests, want 2", pagination.Style, len(queries))
		}
		srv.Close()
	}
}

func TestBehavior_CursorThatIsAURL(t *testing.T) {
	var srv *httptest.Server
	stolen := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { stolen = true }))
	t.Cleanup(other.Close)
	next := map[string]string{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(map[string]any{"results": []int{1}, "next": next[r.URL.Query().Get("page")]})
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), withCredentials())
	pagination := Pagination{Style: PaginationStyleCursor, ItemsField: "results", CursorField: "next", CursorParam: "next"}
	next[""] = srv.URL + "/v1/things?page=2"
	if pages, err := listThings(c, pagination); err != nil || len(pages) != 2 {
		t.Errorf("read %d pages, error %v; want 2 pages", len(pages), err)
	}
	next["2"] = other.URL
	if _, err := listThings(c, pagination); err == nil || stolen {
		t.Errorf("error = %v, other origin contacted = %v; want it refused", err, stolen)
	}
}

func TestBehavior_ListLimitsPageSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[" + strings.Repeat("1,", 1000) + "1]"))
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithMaxResponseBytes(100))
	if _, err := listThings(c, Pagination{}); err == nil || !strings.Contains(err.Error(), "100 bytes") {
		t.Errorf("error = %v, want the size limit", err)
	}
}

// tokenServer answers token requests with the given JSON and counts them.
func tokenServer(t *testing.T, status int, body string, check func(*http.Request) bool) (string, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if check != nil && !check(r) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func TestBehavior_OAuth2TokensAreCached(t *testing.T) {
	for _, expiry := range []string{``, `,"expires_in":20`, `,"expires_in":"3599"`, `,"expires_in":3599.5`, `,"expires_in":null`, `,"expires_in":0`, `,"expires_in":"soon"`, `,"expires_in":99999999999999`} {
		tokenURL, calls := tokenServer(t, 200, `{"access_token":"tok"`+expiry+`}`, nil)
		c := New(WithBaseURL("https://api.test"), WithInterceptors(OAuth2ClientCredentials(tokenURL, "id", "secret", nil)))
		for range 5 {
			req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
			if err != nil {
				t.Fatalf("%s: %v", expiry, err)
			}
			if got := req.Header.Get("Authorization"); got != "Bearer tok" {
				t.Errorf("%s: Authorization = %q", expiry, got)
			}
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("%s: 5 requests made %d token requests, want 1", expiry, got)
		}
	}
}

func TestBehavior_OAuth2ExpiredTokenIsReplaced(t *testing.T) {
	tokenURL, calls := tokenServer(t, 200, `{"access_token":"tok","expires_in":1}`, nil)
	auth := OAuth2ClientCredentials(tokenURL, "id", "secret", nil)
	for range 2 {
		if err := auth(httptest.NewRequest(http.MethodGet, "https://api.test/", nil)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(600 * time.Millisecond)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("made %d token requests, want 2", got)
	}
}

func TestBehavior_OAuth2ClientAuthentication(t *testing.T) {
	inHeader := func(r *http.Request) bool {
		id, secret, ok := r.BasicAuth()
		return ok && id == "my+id" && secret == "s%26cret%2B" && r.PostForm.Get("client_secret") == ""
	}
	inForm := func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "" && r.PostForm.Get("client_id") == "my id" && r.PostForm.Get("client_secret") == "s&cret+"
	}
	public := func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "" && r.PostForm.Get("client_id") == "my id" && !r.PostForm.Has("client_secret")
	}
	for name, tc := range map[string]struct {
		secret string
		check  func(*http.Request) bool
		want   int64
	}{
		"header": {"s&cret+", inHeader, 1},
		"form":   {"s&cret+", inForm, 2},
		"public": {"", public, 1},
	} {
		tokenURL, calls := tokenServer(t, 200, `{"access_token":"tok"}`, tc.check)
		auth := OAuth2Password(tokenURL, "user", "pass", "my id", tc.secret, nil)
		if err := auth(httptest.NewRequest(http.MethodGet, "https://api.test/", nil)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := calls.Load(); got != tc.want {
			t.Errorf("%s: made %d token requests, want %d", name, got, tc.want)
		}
	}
}

func TestBehavior_OAuth2Errors(t *testing.T) {
	body := `{"error":"invalid_grant","error_description":"no user for client-secret-1, try again","debug":"internal"}`
	tokenURL, calls := tokenServer(t, 400, body, nil)
	err := OAuth2ClientCredentials(tokenURL+"/token?tenant=t3nant", "id", "client-secret-1", nil)(httptest.NewRequest(http.MethodGet, "https://api.test/", nil))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"400", "invalid_grant", "try again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	for _, not := range []string{"client-secret-1", "internal"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("error %q contains %q", err, not)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("made %d token requests, want 1: the client was not refused", got)
	}

	huge, _ := tokenServer(t, 200, `{"access_token":"`+strings.Repeat("x", maxAuthResponseBytes)+`"}`, nil)
	if err := OAuth2ClientCredentials(huge, "id", "secret", nil)(httptest.NewRequest(http.MethodGet, "https://api.test/", nil)); err == nil {
		t.Error("a huge token response should be an error")
	}
}

func TestBehavior_DiscoveryRefusesPlainHTTPTokenEndpoint(t *testing.T) {
	contacted := false
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted = true }))
	t.Cleanup(plain.Close)
	discovery := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token_endpoint":"` + plain.URL + `"}`))
	}))
	t.Cleanup(discovery.Close)
	auth := OpenIDConnectWithHTTPClient(discovery.URL, "", "id", "secret", []string{"openid"}, discovery.Client())
	if err := auth(httptest.NewRequest(http.MethodGet, "https://api.test/", nil)); err == nil || contacted {
		t.Errorf("error = %v, contacted = %v; want the endpoint refused", err, contacted)
	}
}

// TestBehavior_TokenRequestsShareClientSettings checks that tls_skip_verify
// and the trace log cover token requests, and that the log has no secrets.
func TestBehavior_TokenRequestsShareClientSettings(t *testing.T) {
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"issued-secret","expires_in":3600}`))
			return
		}
		w.Header().Set("Link", `<https://x.test/a?api_key=query-secret&page=2>; rel="next"`)
		w.Header().Set("Location", "/a?api_key=query-secret#frag")
		w.Header().Set("X-Session-Token", "session-secret")
		_, _ = w.Write([]byte("plain body"))
	}))
	api.Config.ErrorLog = nil
	t.Cleanup(api.Close)
	logFile := filepath.Join(t.TempDir(), "trace.log")
	c := New(
		WithBaseURL(strings.Replace(api.URL, "https://", "https://user:url-secret@", 1)),
		WithTLSSkipVerify(true),
		WithLogging(LoggingConfig{
			LogFile:                logFile,
			CaptureRequestHeaders:  true,
			CaptureRequestBody:     true,
			CaptureResponseHeaders: true,
			CaptureResponseBody:    true,
			RedactHeaders:          []string{"X-Unusual"},
		}),
		withCredentials(),
		WithInterceptors(
			APIKeyAuth("unusual-secret", "header", "X-Unusual"),
			OAuth2ClientCredentials(api.URL+"/token", "id", "client-secret", nil),
		),
	)
	if _, err := do(t, c, http.MethodGet, "/things", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var entry logEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Type == "request" {
			u, err := url.Parse(entry.URL)
			if err != nil {
				t.Fatal(err)
			}
			paths = append(paths, u.Path)
		}
		if strings.Contains(entry.URL, "/token") && entry.Body != "" {
			t.Errorf("the log has the body of a token %s", entry.Type)
		}
		if entry.Type == "response" && strings.HasSuffix(entry.URL, "REDACTED]") && entry.Body == "" {
			t.Error("the log misses the body of an API response")
		}
	}
	if got := strings.Join(paths, " "); got != "/token /things" {
		t.Errorf("logged requests = %s, want /token /things", got)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "secret") {
			t.Errorf("the log contains a secret: %s", line)
		}
	}
}

func TestBehavior_ErrorsHideSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// net/http quotes a Location it cannot parse.
		w.Header().Set("Location", "http://%zz/?"+r.URL.RawQuery)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	closed := httptest.NewServer(nil)
	closed.Close()
	for _, base := range []string{srv.URL, closed.URL} {
		c := New(WithBaseURL(strings.Replace(base, "http://", "http://user:url-secret@", 1)), withCredentials(), WithRetry(0, DefaultRetryPolicy, noWait))
		var traced []string
		WithTrace(func(_ context.Context, event RequestTrace) {
			traced = append(traced, event.Method+" "+event.URL+" "+event.Err.Error())
		})(c)
		_, err := do(t, c, http.MethodGet, "/things/1", nil)
		if err == nil {
			t.Fatal("expected an error")
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			t.Errorf("the error wraps a *url.Error, which has the whole URL: %v", urlErr)
		}
		for _, text := range append(traced, err.Error()) {
			if strings.Contains(text, "secret") || !strings.Contains(text, "/things/1") {
				t.Errorf("text = %q, want the path but no secrets", text)
			}
		}
		if len(traced) != 1 {
			t.Errorf("traced %d attempts, want 1", len(traced))
		}
	}
}
