package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/specsource"
)

// Spec loading for the commands that take --spec, which accepts a local file
// path or an http(s) URL. The loading itself, including the hardening of remote
// fetches, lives in pkg/specsource, shared with the MCP server so the two entry
// points cannot drift apart. This file keeps only the CLI-facing surface: flag
// registration, the flag/config merge, and thin wrappers. Credentials come only
// from environment variables, are read at fetch time, and are never logged.

// defaultMaxLocalSpecBytes is the size limit for local spec files. It is higher
// than the one for remote specs because the user picks the file, and several
// published specs (GitHub, Sentry, Cloudflare) are larger than 10 MiB.
const defaultMaxLocalSpecBytes = 100 << 20

// specAuth describes opt-in authentication for a remote spec fetch. It aliases
// the shared type so the CLI's flag/config merge feeds directly into the
// hardened fetch without a second struct to keep in sync.
type specAuth = specsource.Auth

// remoteSpecOptions controls a remote spec fetch. Fields mirror the shared
// specsource.Options; the CLI carries them separately so the flag/config merge
// can build them without importing the shared type into every test.
type remoteSpecOptions struct {
	// allowHTTP permits http:// URLs (opt-in; https is the default).
	allowHTTP bool
	// maxBytes overrides the size limits for remote and local specs when
	// positive.
	maxBytes int64
	// auth is nil for an unauthenticated fetch.
	auth *specAuth
}

// shared converts the CLI option carrier into the shared fetch options. The
// EIDOS_SPEC_* environment variables work the same way for the CLI and the MCP
// server; a flag wins over its variable.
func (o remoteSpecOptions) shared() (specsource.Options, error) {
	opts := specsource.Options{MaxLocalBytes: defaultMaxLocalSpecBytes}
	if err := opts.ApplyEnv(); err != nil {
		return specsource.Options{}, err
	}
	opts.Auth = o.auth
	opts.AllowHTTP = opts.AllowHTTP || o.allowHTTP
	if o.maxBytes < 0 {
		return specsource.Options{}, fmt.Errorf("--spec-max-bytes must be positive")
	}
	if o.maxBytes > 0 {
		opts.MaxBytes, opts.MaxLocalBytes = o.maxBytes, o.maxBytes
	}
	return opts, nil
}

// remoteSpecFlags carries the opt-in remote-spec options shared by the generate
// and generate-config commands. Credential fields are environment-variable
// names, never values; the loader reads them at fetch time.
type remoteSpecFlags struct {
	allowHTTP       bool
	maxBytes        int64
	authScheme      string
	tokenEnv        string
	usernameEnv     string
	passwordEnv     string
	keyEnv          string
	headerName      string
	tokenURL        string
	clientIDEnv     string
	clientSecretEnv string
}

// registerRemoteSpecFlags binds the --spec-* flags on a command.
func (f *remoteSpecFlags) register(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.allowHTTP, "spec-allow-http", false, "Permit http:// spec and token URLs (https is the default). Spec credentials are then sent unencrypted")
	cmd.Flags().Int64Var(&f.maxBytes, "spec-max-bytes", 0, "Maximum spec size in bytes (default 104857600 for a local file, 10485760 for a URL; also settable with EIDOS_SPEC_MAX_BYTES)")
	cmd.Flags().StringVar(&f.authScheme, "spec-auth-scheme", "", "Authenticate a remote spec fetch: bearer, basic, apiKey, or oauth2-client-credentials (credential values come from environment variables, never flags)")
	cmd.Flags().StringVar(&f.tokenEnv, "spec-token-env", "", "Environment variable holding the bearer token for --spec-auth-scheme bearer")
	cmd.Flags().StringVar(&f.usernameEnv, "spec-username-env", "", "Environment variable holding the username for --spec-auth-scheme basic")
	cmd.Flags().StringVar(&f.passwordEnv, "spec-password-env", "", "Environment variable holding the password for --spec-auth-scheme basic")
	cmd.Flags().StringVar(&f.keyEnv, "spec-key-env", "", "Environment variable holding the API key for --spec-auth-scheme apiKey")
	cmd.Flags().StringVar(&f.headerName, "spec-header-name", "", "Header name the apiKey scheme sends the key in")
	cmd.Flags().StringVar(&f.tokenURL, "spec-token-url", "", "OAuth2 token endpoint for --spec-auth-scheme oauth2-client-credentials")
	cmd.Flags().StringVar(&f.clientIDEnv, "spec-client-id-env", "", "Environment variable holding the OAuth2 client ID")
	cmd.Flags().StringVar(&f.clientSecretEnv, "spec-client-secret-env", "", "Environment variable holding the OAuth2 client secret")
}

// options merges CLI flags over generator.yaml spec.auth defaults (flags win)
// into the loader's options. Only non-empty flag values override config so an
// absent flag inherits the config's auth section.
func (f *remoteSpecFlags) options(cfg *config.Config) remoteSpecOptions {
	opts := remoteSpecOptions{allowHTTP: f.allowHTTP, maxBytes: f.maxBytes}
	auth := &specAuth{
		Scheme:          f.authScheme,
		HeaderName:      f.headerName,
		TokenEnv:        f.tokenEnv,
		UsernameEnv:     f.usernameEnv,
		PasswordEnv:     f.passwordEnv,
		KeyEnv:          f.keyEnv,
		TokenURL:        f.tokenURL,
		ClientIDEnv:     f.clientIDEnv,
		ClientSecretEnv: f.clientSecretEnv,
	}
	if cfg != nil && cfg.Spec.Auth != nil {
		ca := cfg.Spec.Auth
		if auth.Scheme == "" {
			auth.Scheme = ca.Scheme
		}
		if auth.HeaderName == "" {
			auth.HeaderName = ca.HeaderName
		}
		if auth.TokenEnv == "" {
			auth.TokenEnv = ca.TokenEnv
		}
		if auth.UsernameEnv == "" {
			auth.UsernameEnv = ca.UsernameEnv
		}
		if auth.PasswordEnv == "" {
			auth.PasswordEnv = ca.PasswordEnv
		}
		if auth.KeyEnv == "" {
			auth.KeyEnv = ca.KeyEnv
		}
		if auth.TokenURL == "" {
			auth.TokenURL = ca.TokenURL
		}
		if auth.ClientIDEnv == "" {
			auth.ClientIDEnv = ca.ClientIDEnv
		}
		if auth.ClientSecretEnv == "" {
			auth.ClientSecretEnv = ca.ClientSecretEnv
		}
	}
	if strings.TrimSpace(auth.Scheme) != "" {
		opts.auth = auth
	}
	return opts
}

// loadSpecBytes loads the spec named by specArg: a local file via the shared
// resolver (the historical path) or a remote URL via a hardened HTTP fetch. It
// returns the raw bytes and the HTTP Content-Type (empty for local files) so
// callers can route JSON vs YAML parsing. The fetch runs on ctx so a Ctrl-C
// aborts it. Credentials never appear in returned errors.
func loadSpecBytes(ctx context.Context, specArg string, opts remoteSpecOptions) ([]byte, string, error) {
	if specArg == "-" {
		return nil, "", fmt.Errorf(`reading the spec from standard input with "-" is not supported; pass a file path, such as /dev/stdin`)
	}
	shared, err := opts.shared()
	if err != nil {
		return nil, "", err
	}
	return specsource.LoadSpec(ctx, specArg, shared)
}
