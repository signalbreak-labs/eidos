// Package specsource is the single source of truth for loading OpenAPI spec
// (and generator.yaml) inputs across the CLI and the MCP server: one reference
// resolution (local path, file:// URL, http(s):// URL, or inline content
// sentinel) and one hardened remote fetch, so the entry points cannot drift
// apart.
//
// Local reads are bounded while reading, so a device or an endless file cannot
// exhaust memory. A remote fetch, and the OAuth2 token request that may precede
// it, is https-only by default, refuses hosts that are not on the public
// internet, has a timeout that includes DNS resolution and a response cap, and:
//   - runs on the caller's context, so a Ctrl-C in the CLI or a client
//     disconnect in the MCP server aborts an in-flight download;
//   - dials exactly the IP addresses the host guard validated, so a host whose
//     DNS answer changes between the check and the connect cannot reach an
//     internal address (a request through a configured proxy is the exception:
//     the proxy resolves and connects to the host);
//   - never sends credentials to a redirect target on another origin.
package specsource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTimeout caps a remote spec fetch, including DNS resolution and the
	// OAuth2 token request, if any.
	DefaultTimeout = 30 * time.Second
	// DefaultMaxBytes caps a remote response body and, unless
	// Options.MaxLocalBytes says otherwise, a local file (10 MiB).
	DefaultMaxBytes = 10 << 20
	// maxConfigBytes caps a generator.yaml file. Options.MaxBytes does not
	// apply: raising the spec limit says nothing about the config.
	maxConfigBytes = 10 << 20
)

// maxBytesHint tells the user how to raise the spec size limit. It applies to
// every entry point that loads specs through this package.
const maxBytesHint = "raise the limit with --spec-max-bytes or EIDOS_SPEC_MAX_BYTES, or use a smaller spec"

// ErrNotASourceRef signals that a string is not a file path or URL, so the
// caller can treat it as inline spec/config content.
var ErrNotASourceRef = errors.New("not a source reference")

// Auth describes opt-in authentication for a remote spec fetch. Credential
// fields name environment variables; values are read at request time and never
// logged.
type Auth struct {
	Scheme          string // bearer | basic | apiKey | oauth2-client-credentials
	HeaderName      string
	TokenEnv        string
	UsernameEnv     string
	PasswordEnv     string
	KeyEnv          string
	TokenURL        string
	ClientIDEnv     string
	ClientSecretEnv string
}

// Options controls reference resolution and remote fetches.
type Options struct {
	// AllowHTTP permits http:// URLs (opt-in; https is the default).
	AllowHTTP bool
	// AllowPrivate relaxes the SSRF guard for the INITIAL host only (never for
	// redirect targets). Set from EIDOS_SPEC_ALLOW_PRIVATE=1, an explicit
	// operator escape hatch for local development against a private mock server.
	AllowPrivate bool
	// InlineFallback controls how a string that is neither a URL nor a resolvable
	// file reference is treated. When true (MCP tools), the string is returned as
	// ErrNotASourceRef so the caller treats it as inline content. When false
	// (CLI --spec), the string is read as a literal file path, so a bare
	// filename that does not exist reports a clear file-read error instead of
	// being silently re-parsed as a spec body.
	InlineFallback bool
	// Auth attaches credentials to a remote fetch (CLI-only today).
	Auth *Auth
	// Timeout caps a remote fetch; zero selects DefaultTimeout.
	Timeout time.Duration
	// MaxBytes caps a remote response body; zero selects DefaultMaxBytes.
	MaxBytes int64
	// MaxLocalBytes caps a local spec file; zero selects MaxBytes.
	MaxLocalBytes int64
	// RegularFilesOnly rejects local references to anything but a regular file.
	// It is for callers whose references are untrusted (MCP tools): opening a
	// FIFO would block the call forever. The CLI leaves it unset so shell
	// process substitution (--spec <(...)) works.
	RegularFilesOnly bool

	// proxy selects the proxy for a request; nil uses the standard proxy
	// environment variables. Tests set it because net/http reads those
	// variables only once per process.
	proxy func(*http.Request) (*url.URL, error)
	// isPublic is the host policy; nil uses isPublicIP. Tests replace it to
	// follow redirects between servers on 127.0.0.1.
	isPublic func(net.IP) bool
}

// withDefaults fills zero-valued tuning fields so callers can pass a partial
// Options struct safely.
func (o Options) withDefaults() Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxLocalBytes <= 0 {
		o.MaxLocalBytes = o.MaxBytes
	}
	if o.proxy == nil {
		o.proxy = http.ProxyFromEnvironment
	}
	if o.isPublic == nil {
		o.isPublic = isPublicIP
	}
	return o
}

// ApplyEnv sets the options an operator controls through the environment, which
// are the same for the CLI and the MCP server:
//   - EIDOS_SPEC_ALLOW_HTTP=1 permits http:// URLs;
//   - EIDOS_SPEC_ALLOW_PRIVATE=1 permits a private initial host;
//   - EIDOS_SPEC_MAX_BYTES overrides both size limits.
func (o *Options) ApplyEnv() error {
	o.AllowHTTP = os.Getenv("EIDOS_SPEC_ALLOW_HTTP") == "1"
	o.AllowPrivate = os.Getenv("EIDOS_SPEC_ALLOW_PRIVATE") == "1"
	if value := os.Getenv("EIDOS_SPEC_MAX_BYTES"); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil || limit <= 0 {
			return fmt.Errorf("EIDOS_SPEC_MAX_BYTES must be a positive number of bytes, got %q", value)
		}
		o.MaxBytes, o.MaxLocalBytes = limit, limit
	}
	return nil
}

// IsURL reports whether ref names a remote http(s) URL rather than a local file
// path. Non-http(s) schemes (e.g. file://, ftp://) are not treated as remote.
func IsURL(ref string) bool {
	u, ok := parseURL(ref)
	if !ok {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return true
	}
	return false
}

// LocalPath returns the absolute, cleaned filesystem path named by ref. It returns
// false for remote URLs, inline content, missing files, and directories.
func LocalPath(ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}
	path := ref
	if u, ok := parseURL(ref); ok {
		var err error
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			return "", false
		case "file":
			if path, err = fileURLPath(u); err != nil {
				return "", false
			}
		case "":
		default:
			return "", false
		}
	}
	path = expandHome(path)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return "", false
	}
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	return abs, true
}

// LoadSpec resolves ref to spec bytes: a local file path, a file:// URL, or an
// http(s):// URL. It returns ErrNotASourceRef when the string is not a source
// reference and InlineFallback is set, so the caller can fall back to
// inline-content handling. It returns the HTTP Content-Type (empty for local
// files) so callers can route JSON vs YAML parsing.
func LoadSpec(ctx context.Context, ref string, opts Options) ([]byte, string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, "", ErrNotASourceRef
	}
	opts = opts.withDefaults()

	if u, ok := parseURL(ref); ok {
		switch strings.ToLower(u.Scheme) {
		case "http", "https":
			return FetchURL(ctx, ref, opts)
		case "file":
			path, err := fileURLPath(u)
			if err != nil {
				return nil, "", err
			}
			return readSpecFile(path, opts)
		}
		// Other schemes (ftp://, etc.) are not supported; fall through to the
		// path check, then inline content.
	}

	if explicitPath(ref) {
		return readSpecFile(expandHome(ref), opts)
	}

	// A bare relative filename that resolves to an existing file (e.g.
	// "api.yaml") is treated as a file reference. A string that is not an
	// existing file falls through to inline-content handling, so a malformed
	// inline spec is reported as an OpenAPI parse error rather than a missing
	// file.
	if info, err := os.Stat(ref); err == nil && !info.IsDir() {
		return readSpecFile(ref, opts)
	}

	if !opts.InlineFallback {
		// CLI-style: a bare filename that does not exist is still a required
		// file path; report the read error instead of re-parsing it as inline.
		return readSpecFile(ref, opts)
	}
	return nil, "", ErrNotASourceRef
}

// LoadConfig resolves ref to generator.yaml bytes from a local file path or a
// file:// URL. Unlike spec references, remote http(s):// config URLs are not
// resolved: a generator.yaml is small and local, and accepting remote URLs
// would widen the SSRF surface for no real benefit — pass inline content or a
// local path instead. It returns ErrNotASourceRef for strings that are not file
// references, so the caller can fall back to inline-content handling.
func LoadConfig(ctx context.Context, ref string, opts Options) ([]byte, error) {
	// Honor cancellation before the file read (a local file read is not
	// itself cancellable): a client disconnect aborts the load instead of
	// doing the I/O into a dead connection.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, ErrNotASourceRef
	}

	if u, ok := parseURL(ref); ok && strings.EqualFold(u.Scheme, "file") {
		path, err := fileURLPath(u)
		if err != nil {
			return nil, err
		}
		return readConfigFile(path, opts)
	}

	if explicitPath(ref) {
		return readConfigFile(expandHome(ref), opts)
	}

	// A bare relative filename that resolves to an existing file (e.g.
	// "generator.yaml") is treated as a config file reference.
	if info, err := os.Stat(ref); err == nil && !info.IsDir() {
		return readConfigFile(ref, opts)
	}

	if !opts.InlineFallback {
		return readConfigFile(ref, opts)
	}
	return nil, ErrNotASourceRef
}

// errTooLarge reports that a file is larger than the limit it was read with.
var errTooLarge = errors.New("file is too large")

// readSpecFile reads a local spec file of at most opts.MaxLocalBytes.
func readSpecFile(path string, opts Options) ([]byte, string, error) {
	data, err := readLimited(path, opts.MaxLocalBytes, opts.RegularFilesOnly)
	if errors.Is(err, errTooLarge) {
		return nil, "", fmt.Errorf("spec file %q exceeds the %d-byte maximum; %s", path, opts.MaxLocalBytes, maxBytesHint)
	}
	if err != nil {
		return nil, "", fmt.Errorf("failed to read spec file %q: %w", path, err)
	}
	return data, "", nil
}

// readConfigFile reads a local generator.yaml file.
func readConfigFile(path string, opts Options) ([]byte, error) {
	data, err := readLimited(path, maxConfigBytes, opts.RegularFilesOnly)
	if errors.Is(err, errTooLarge) {
		return nil, fmt.Errorf("config file %q exceeds the %d-byte maximum", path, maxConfigBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read config file %q: %w", path, err)
	}
	return data, nil
}

// readLimited reads at most maxBytes from path. The limit applies while
// reading, not to the finished buffer, so a device such as /dev/zero or a huge
// file fails without being held in memory first.
func readLimited(path string, maxBytes int64, regularOnly bool) ([]byte, error) {
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, errors.New("is a directory")
	}
	if regularOnly && !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, errTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // read-only file; nothing to flush
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errTooLarge
	}
	return data, nil
}

// expandHome replaces a leading ~/ with the user's home directory.
func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// fileURLPath returns the local filesystem path for a file:// URL. A host other
// than localhost names a file on another machine, which is usually a mistake
// for a relative path (file://specs/api.yaml): reading the path without the
// host would open an unrelated file.
func fileURLPath(u *url.URL) (string, error) {
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", fmt.Errorf("file URL %q names the host %q; use file:///absolute/path, or a plain path for a relative one", u.Redacted(), u.Host)
	}
	if u.Path == "" {
		return "", fmt.Errorf("file URL %q has no absolute path; use file:///absolute/path, or a plain path for a relative one", u.Redacted())
	}
	path := u.Path
	// On Windows, file:///C:/specs/api.yaml has the path /C:/specs/api.yaml,
	// which names no file until the slash before the drive letter is removed.
	if rest, ok := strings.CutPrefix(path, "/"); ok && filepath.VolumeName(rest) != "" {
		path = rest
	}
	return filepath.FromSlash(expandHome(path)), nil
}

// parseURL parses ref as a URL. A Windows path that starts with a drive letter
// or a share is not one, although C:\specs\api.yaml parses as a URL with the
// scheme "c".
func parseURL(ref string) (*url.URL, bool) {
	if filepath.VolumeName(ref) != "" {
		return nil, false
	}
	u, err := url.Parse(ref)
	return u, err == nil
}

// explicitPath reports whether ref can only be a file path: an absolute path,
// or one relative to the working or home directory. On Windows, this includes
// C:\specs\api.yaml and .\api.yaml.
func explicitPath(ref string) bool {
	if filepath.IsAbs(ref) {
		return true
	}
	prefixes := []string{"/", "./", "../", "~/"}
	if os.PathSeparator == '\\' {
		prefixes = append(prefixes, `\`, `.\`, `..\`)
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(ref, prefix) {
			return true
		}
	}
	return false
}
