package ext

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultHTTPTimeout bounds outbound HTTP requests created by NewSafeHTTPClient,
// SettingsCheckClient, and HubHTTPClient when a caller does not specify a positive timeout.
const DefaultHTTPTimeout = 30 * time.Second

// ErrResponseTooLarge is returned by ReadBounded when the underlying reader yields
// more than the configured maximum number of bytes.
var ErrResponseTooLarge = errors.New("ext: HTTP response body too large")

// ErrInvalidProxy is returned by a fail-closed RoundTripper when an outbound HTTP client
// is configured with an invalid proxy URL.
var ErrInvalidProxy = errors.New("ext: invalid HTTP proxy configuration")

// NoRedirectCheck is an http.Client.CheckRedirect policy that never follows redirects,
// returning http.ErrUseLastResponse so the caller receives the 3xx response directly.
// Use it on outbound clients carrying Bearer/Basic credentials, API keys, or OAuth
// payloads so a 302/307/308 redirect cannot leak headers or replay request bodies.
func NoRedirectCheck(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// SafeHTTPClientOption configures an *http.Client created by NewSafeHTTPClient.
type SafeHTTPClientOption func(*http.Client)

// WithTransport sets the RoundTripper on a client created by NewSafeHTTPClient.
// A nil RoundTripper is ignored.
func WithTransport(rt http.RoundTripper) SafeHTTPClientOption {
	return func(c *http.Client) {
		if rt != nil {
			c.Transport = rt
		}
	}
}

// WithProxyURL configures a cloned default transport to route requests through u.
// A nil URL leaves the transport unchanged. An invalid non-nil URL installs a
// fail-closed RoundTripper that rejects every request with ErrInvalidProxy instead
// of falling back to a direct connection.
func WithProxyURL(u *url.URL) SafeHTTPClientOption {
	return func(c *http.Client) {
		if u == nil {
			return
		}
		if err := validateProxyURL(u); err != nil {
			c.Transport = refusingRoundTripper{err: err}
			return
		}
		cp := *u
		t := cloneDefaultTransport()
		t.Proxy = http.ProxyURL(&cp)
		c.Transport = t
	}
}

// NewSafeHTTPClient constructs an *http.Client with a bounded timeout and
// NoRedirectCheck installed. Non-positive timeouts fall back to DefaultHTTPTimeout.
func NewSafeHTTPClient(timeout time.Duration, opts ...SafeHTTPClientOption) *http.Client {
	if timeout <= 0 {
		timeout = DefaultHTTPTimeout
	}
	c := &http.Client{
		Timeout:       timeout,
		CheckRedirect: NoRedirectCheck,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	// Re-assert redirect refusal regardless of options so callers always receive a guarded client.
	c.CheckRedirect = NoRedirectCheck
	return c
}

// CloneNoRedirectClient returns a shallow copy of base with NoRedirectCheck installed,
// leaving base untouched. A nil base yields NewSafeHTTPClient(DefaultHTTPTimeout).
func CloneNoRedirectClient(base *http.Client) *http.Client {
	if base == nil {
		return NewSafeHTTPClient(DefaultHTTPTimeout)
	}
	cp := *base
	cp.CheckRedirect = NoRedirectCheck
	return &cp
}

// ReadBounded reads at most maxBytes from r. If r produces more than maxBytes,
// ReadBounded stops after reading maxBytes+1 bytes and returns the first maxBytes
// alongside a wrapped ErrResponseTooLarge error.
func ReadBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, errors.New("ext: nil reader")
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("ext: invalid maxBytes %d", maxBytes)
	}
	if maxBytes == math.MaxInt64 {
		return io.ReadAll(r)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return data[:maxBytes], fmt.Errorf("%w: exceeds %d bytes", ErrResponseTooLarge, maxBytes)
	}
	return data, nil
}

// refusingRoundTripper fails closed on every request without dialing any network endpoint.
type refusingRoundTripper struct {
	err error
}

func (r refusingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, r.err
}

func cloneDefaultTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok && t != nil {
		return t.Clone()
	}
	return &http.Transport{}
}

func parseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		// Omit raw URL from the error so proxy credentials are never logged or surfaced.
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidProxy)
	}
	if err := validateProxyURL(u); err != nil {
		return nil, err
	}
	return u, nil
}

func validateProxyURL(u *url.URL) error {
	if u == nil {
		return nil
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	case "":
		return fmt.Errorf("%w: missing scheme", ErrInvalidProxy)
	default:
		return fmt.Errorf("%w: unsupported scheme %q", ErrInvalidProxy, u.Scheme)
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("%w: missing host", ErrInvalidProxy)
	}
	return nil
}
