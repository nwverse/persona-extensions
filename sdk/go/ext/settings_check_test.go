package ext

import (
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

// A settings check's client goes through the check's proxy, with its credential (#8459).
func TestSettingsCheckClientUsesTheChecksProxy(t *testing.T) {
	var got struct{ auth, url string }
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.auth, got.url = r.Header.Get("Proxy-Authorization"), r.URL.String()
		_, _ = io.WriteString(w, "through")
	}))
	defer proxy.Close()
	params := wire.SettingsCheckParams{Proxy: "http://ext:check-cred@" + strings.TrimPrefix(proxy.URL, "http://")}
	c := SettingsCheckClient(params)
	if c.Timeout != DefaultHTTPTimeout {
		t.Fatalf("Timeout = %v, want %v", c.Timeout, DefaultHTTPTimeout)
	}
	if c.CheckRedirect == nil {
		t.Fatal("SettingsCheckClient with proxy has nil CheckRedirect")
	}
	res, err := c.Get("http://gateway.example.com/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(body) != "through" {
		t.Fatalf("body %q: not through the proxy", body)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ext:check-cred")); got.auth != want {
		t.Fatalf("Proxy-Authorization %q, want the check's credential", got.auth)
	}
	if got.url != "http://gateway.example.com/health" {
		t.Fatalf("proxy got %q", got.url)
	}
}

// Without a check proxy (an older hub, a program outside the proxy) it is a guarded direct client.
func TestSettingsCheckClientWithoutProxy(t *testing.T) {
	c := SettingsCheckClient(wire.SettingsCheckParams{})
	if c == nil || c.Transport != nil || c == http.DefaultClient {
		t.Fatalf("empty proxy: want a client of its own on the default transport, got %+v", c)
	}
	if c.Timeout != DefaultHTTPTimeout {
		t.Fatalf("Timeout = %v, want %v", c.Timeout, DefaultHTTPTimeout)
	}
	if c.CheckRedirect == nil {
		t.Fatal("empty proxy client has nil CheckRedirect")
	}
}

// An invalid non-empty check proxy must fail closed with zero direct requests and never echo proxy secrets.
func TestSettingsCheckClientInvalidProxyFailsClosed(t *testing.T) {
	var directHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	const proxySecret = "super-secret-proxy-pass"
	badProxies := []string{
		"::not a url",
		"http://",
		"http://:8080",
		"http://proxy.example.com:",
		"ftp://proxy.example.com:21",
		"127.0.0.1:8080",
		"   ",
		"http://user:" + proxySecret + "@bad host:8080",
	}
	for _, raw := range badProxies {
		c := SettingsCheckClient(wire.SettingsCheckParams{Proxy: raw})
		if c == nil {
			t.Fatalf("proxy %q: returned nil client", raw)
		}
		if c.Timeout != DefaultHTTPTimeout {
			t.Fatalf("proxy %q: Timeout = %v, want %v", raw, c.Timeout, DefaultHTTPTimeout)
		}
		if c.CheckRedirect == nil {
			t.Fatalf("proxy %q: nil CheckRedirect", raw)
		}
		resp, err := c.Get(target.URL + "/probe")
		if resp != nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, ErrInvalidProxy) {
			t.Fatalf("proxy %q: err = %v, want ErrInvalidProxy", raw, err)
		}
		if strings.Contains(err.Error(), proxySecret) {
			t.Fatalf("proxy %q: error leaked proxy credentials: %v", raw, err)
		}
	}
	if got := directHits.Load(); got != 0 {
		t.Fatalf("invalid proxy failed open with %d direct request(s)", got)
	}
}

// SettingsCheckClient never follows 302/307 redirects on either direct or proxied paths.
func TestSettingsCheckClientDoesNotFollowRedirects(t *testing.T) {
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var targetHits atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()

			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target.URL+"/leak", code)
			}))
			defer source.Close()

			c := SettingsCheckClient(wire.SettingsCheckParams{})
			req, err := http.NewRequest(http.MethodGet, source.URL+"/check", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer check-secret")
			resp, err := c.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != code {
				t.Fatalf("status = %d, want %d", resp.StatusCode, code)
			}
			if got := targetHits.Load(); got != 0 {
				t.Fatalf("redirect target contacted %d time(s), want 0", got)
			}
		})
	}
}
