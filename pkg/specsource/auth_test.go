package specsource

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func newSpecRequest(t *testing.T) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/api.yaml", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	return r
}

func TestApplyAuth(t *testing.T) {
	t.Setenv("EIDOS_TEST_SET", "value")
	t.Setenv("EIDOS_TEST_SET2", "value2")
	t.Setenv("EIDOS_TEST_EMPTY", "")

	for name, tc := range map[string]struct {
		auth       *Auth
		wantHeader string
		wantValue  string
		wantErr    string
	}{
		"none":         {},
		"no scheme":    {auth: &Auth{}},
		"unknown":      {auth: &Auth{Scheme: "nope"}, wantErr: "unknown spec auth scheme"},
		"bearer":       {auth: &Auth{Scheme: "Bearer", TokenEnv: "EIDOS_TEST_SET"}, wantHeader: "Authorization", wantValue: "Bearer value"},
		"bearer unset": {auth: &Auth{Scheme: "bearer", TokenEnv: "EIDOS_TEST_EMPTY"}, wantErr: "EIDOS_TEST_EMPTY"},
		"bearer no variable": {
			auth: &Auth{Scheme: "bearer"}, wantErr: "requires the name of the environment variable",
		},
		"basic": {
			auth:       &Auth{Scheme: "basic", UsernameEnv: "EIDOS_TEST_SET", PasswordEnv: "EIDOS_TEST_SET2"},
			wantHeader: "Authorization", wantValue: "Basic dmFsdWU6dmFsdWUy",
		},
		"basic without password": {
			auth: &Auth{Scheme: "basic", UsernameEnv: "EIDOS_TEST_SET", PasswordEnv: "EIDOS_TEST_EMPTY"}, wantErr: "password",
		},
		"basic without username": {
			auth: &Auth{Scheme: "basic", UsernameEnv: "EIDOS_TEST_EMPTY", PasswordEnv: "EIDOS_TEST_SET"}, wantErr: "username",
		},
		"apiKey": {
			auth:       &Auth{Scheme: "apiKey", KeyEnv: "EIDOS_TEST_SET", HeaderName: "X-API-Key"},
			wantHeader: "X-API-Key", wantValue: "value",
		},
		"apiKey unset":          {auth: &Auth{Scheme: "apikey", KeyEnv: "EIDOS_TEST_EMPTY", HeaderName: "X-API-Key"}, wantErr: "EIDOS_TEST_EMPTY"},
		"apiKey without header": {auth: &Auth{Scheme: "apikey", KeyEnv: "EIDOS_TEST_SET"}, wantErr: "header_name"},
		"oauth2 without token URL": {
			auth:    &Auth{Scheme: "oauth2-client-credentials", ClientIDEnv: "EIDOS_TEST_SET", ClientSecretEnv: "EIDOS_TEST_SET"},
			wantErr: "token_url",
		},
		"oauth2 without secret": {
			auth: &Auth{
				Scheme: "oauth2-client-credentials", TokenURL: "https://127.0.0.1/token",
				ClientIDEnv: "EIDOS_TEST_SET", ClientSecretEnv: "EIDOS_TEST_EMPTY",
			},
			wantErr: "client secret",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSpecRequest(t)
			header, err := applyAuth(r, Options{Auth: tc.auth})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("applyAuth: %v", err)
			}
			if header != tc.wantHeader {
				t.Errorf("header = %q, want %q", header, tc.wantHeader)
			}
			if header != "" && r.Header.Get(header) != tc.wantValue {
				t.Errorf("%s = %q, want %q", header, r.Header.Get(header), tc.wantValue)
			}
		})
	}
}

func TestApplyAuth_OAuth2ClientCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.Form.Get("grant_type") != "client_credentials" {
			t.Errorf("grant_type = %q", r.Form.Get("grant_type"))
		}
		if r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "sec" {
			t.Errorf("client creds not sent: %q / %q", r.Form.Get("client_id"), r.Form.Get("client_secret"))
		}
		_, _ = fmt.Fprint(w, `{"access_token":"oauth-tok"}`) //nolint:errcheck // test handler
	}))
	defer srv.Close()

	t.Setenv("EIDOS_TEST_CID", "cid")
	t.Setenv("EIDOS_TEST_CSECRET", "sec")
	opts := testFetchOptions()
	opts.Auth = &Auth{
		Scheme: "oauth2-client-credentials", TokenURL: srv.URL,
		ClientIDEnv: "EIDOS_TEST_CID", ClientSecretEnv: "EIDOS_TEST_CSECRET",
	}
	r := newSpecRequest(t)
	if _, err := applyAuth(r, opts); err != nil {
		t.Fatalf("applyAuth: %v", err)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer oauth-tok" {
		t.Errorf("Authorization = %q, want Bearer oauth-tok", got)
	}
}

// The token request carries the client secret, so it must meet the same rules
// as the spec fetch.
func TestFetchClientCredentialsToken_Safeguards(t *testing.T) {
	var secondHop bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { secondHop = true }))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	for name, tc := range map[string]struct {
		tokenURL string
		opts     Options
		wantErr  string
	}{
		"http without opt-in":   {tokenURL: redirector.URL, opts: Options{AllowPrivate: true}, wantErr: "https is required"},
		"private host":          {tokenURL: redirector.URL, opts: Options{AllowHTTP: true}, wantErr: "SSRF guard"},
		"redirect":              {tokenURL: redirector.URL, opts: testFetchOptions(), wantErr: "does not follow"},
		"credentials in URL":    {tokenURL: "https://u:p@127.0.0.1/token", opts: testFetchOptions(), wantErr: "must not embed credentials"},
		"URL that cannot parse": {tokenURL: "://bad", opts: testFetchOptions(), wantErr: "failed to parse token URL"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := fetchClientCredentialsToken(context.Background(), tc.tokenURL, "id", "secret", tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
	if secondHop {
		t.Error("the token request followed a redirect")
	}
}

// A redirect can lead to any host, so the credentials must not follow it, not
// even when the chain returns to the original host.
func TestFetchURL_CredentialsStayOnTheirOrigin(t *testing.T) {
	var got http.Header
	var origin, other *httptest.Server
	other = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/back" {
			http.Redirect(w, r, origin.URL+"/spec", http.StatusFound)
			return
		}
		got = r.Header.Clone()
		if r.URL.Path == "/denied" {
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer other.Close()
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/spec", http.StatusFound)
		case "/cross":
			http.Redirect(w, r, other.URL+"/spec", http.StatusFound)
		case "/cross-denied":
			http.Redirect(w, r, other.URL+"/denied", http.StatusFound)
		case "/there-and-back":
			http.Redirect(w, r, other.URL+"/back", http.StatusFound)
		default:
			got = r.Header.Clone()
		}
	}))
	defer origin.Close()

	t.Setenv("EIDOS_TEST_KEY", "s3cret")
	for name, auth := range map[string]*Auth{
		"X-Api-Key":     {Scheme: "apiKey", KeyEnv: "EIDOS_TEST_KEY", HeaderName: "X-API-Key"},
		"Authorization": {Scheme: "bearer", TokenEnv: "EIDOS_TEST_KEY"},
	} {
		opts := Options{AllowHTTP: true, Auth: auth, isPublic: func(net.IP) bool { return true }}
		for path, wantSent := range map[string]bool{
			"/spec": true, "/same": true, "/cross": false, "/there-and-back": false,
		} {
			got = nil
			if _, _, err := FetchURL(context.Background(), origin.URL+path, opts); err != nil {
				t.Fatalf("%s %s: %v", name, path, err)
			}
			if sent := got.Get(name) != ""; sent != wantSent {
				t.Errorf("%s %s: credential sent to the final host = %v, want %v", name, path, sent, wantSent)
			}
		}
		if _, _, err := FetchURL(context.Background(), origin.URL+"/cross-denied", opts); err == nil || !strings.Contains(err.Error(), "only sent to the original host") {
			t.Errorf("%s: error after a cross-origin redirect = %v, want it to explain the missing credentials", name, err)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"https://a.example/x", "https://A.example:443/y", true},
		{"http://a.example/x", "https://a.example/y", true},
		{"https://a.example/x", "http://a.example/y", false},
		{"http://a.example:8080/x", "https://a.example/y", false},
		{"https://a.example/x", "https://a.example:8443/y", false},
		{"https://a.example/x", "https://b.a.example/y", false},
	} {
		from, err := url.Parse(tc.from)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.from, err)
		}
		to, err := url.Parse(tc.to)
		if err != nil {
			t.Fatalf("parse %q: %v", tc.to, err)
		}
		if got := sameOrigin(from, to); got != tc.want {
			t.Errorf("sameOrigin(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
