package ext

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countingReader struct {
	r    io.Reader
	read int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

type failingReader struct {
	err error
}

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

func TestNewSafeHTTPClientDoesNotFollowRedirectsOrLeakCredentials(t *testing.T) {
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		for _, auth := range []struct {
			name   string
			header string
		}{
			{name: "bearer", header: "Bearer secret-bearer-token"},
			{name: "basic", header: "Basic dXNlcjpzZWNyZXQ="},
		} {
			t.Run(http.StatusText(code)+"/"+auth.name, func(t *testing.T) {
				var targetHits atomic.Int32
				var targetMu sync.Mutex
				var targetAuths []string
				target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					targetHits.Add(1)
					targetMu.Lock()
					targetAuths = append(targetAuths, r.Header.Get("Authorization"))
					targetMu.Unlock()
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, "leaked")
				}))
				defer target.Close()

				var sourceHits atomic.Int32
				var sourceAuth atomic.Value
				source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					sourceHits.Add(1)
					sourceAuth.Store(r.Header.Get("Authorization"))
					http.Redirect(w, r, target.URL+"/collect", code)
				}))
				defer source.Close()

				client := NewSafeHTTPClient(5 * time.Second)
				req, err := http.NewRequest(http.MethodPost, source.URL+"/api", strings.NewReader("payload"))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", auth.header)

				resp, err := client.Do(req)
				if err != nil {
					t.Fatalf("Do: %v", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != code {
					t.Fatalf("status = %d, want %d", resp.StatusCode, code)
				}
				if got := sourceHits.Load(); got != 1 {
					t.Fatalf("source hits = %d, want 1", got)
				}
				if got, _ := sourceAuth.Load().(string); got != auth.header {
					t.Fatalf("source Authorization = %q, want %q", got, auth.header)
				}
				if got := targetHits.Load(); got != 0 {
					targetMu.Lock()
					seen := append([]string(nil), targetAuths...)
					targetMu.Unlock()
					t.Fatalf("redirect target contacted %d time(s) with Authorization=%v; want 0", got, seen)
				}
			})
		}
	}
}

func TestCloneNoRedirectClientDoesNotMutateCaller(t *testing.T) {
	nilCopy := CloneNoRedirectClient(nil)
	if nilCopy == nil || nilCopy.CheckRedirect == nil || nilCopy.Timeout != DefaultHTTPTimeout {
		t.Fatalf("CloneNoRedirectClient(nil) = %+v, want timeout %v and CheckRedirect", nilCopy, DefaultHTTPTimeout)
	}

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/final", http.StatusFound)
	}))
	defer source.Close()

	customTransport := cloneDefaultTransport()
	caller := &http.Client{
		Timeout:   7 * time.Second,
		Transport: customTransport,
	}

	cloned := CloneNoRedirectClient(caller)
	if cloned == caller {
		t.Fatal("CloneNoRedirectClient returned caller pointer instead of a shallow copy")
	}
	if caller.CheckRedirect != nil {
		t.Fatal("CloneNoRedirectClient mutated caller.CheckRedirect")
	}
	if cloned.Timeout != caller.Timeout || cloned.Transport != caller.Transport {
		t.Fatalf("cloned client did not preserve Timeout/Transport: got %+v", cloned)
	}
	if cloned.CheckRedirect == nil {
		t.Fatal("cloned client missing CheckRedirect")
	}

	// Verify concurrent use of cloned client while caller stays untouched under -race.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := CloneNoRedirectClient(caller)
			resp, err := c.Get(source.URL)
			if err != nil {
				t.Errorf("cloned Get: %v", err)
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusFound {
				t.Errorf("cloned status = %d, want 302", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("cloned client followed redirect %d time(s)", got)
	}
	if caller.CheckRedirect != nil {
		t.Fatal("caller.CheckRedirect was mutated after concurrent clones")
	}

	// Even when caller defines a permissive CheckRedirect, CloneNoRedirectClient overrides only the copy.
	var callerPolicyCalled atomic.Bool
	permissive := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			callerPolicyCalled.Store(true)
			return nil
		},
	}
	guarded := CloneNoRedirectClient(permissive)
	resp, err := guarded.Get(source.URL)
	if err != nil {
		t.Fatalf("guarded Get: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("guarded status = %d, want 302", resp.StatusCode)
	}
	if callerPolicyCalled.Load() {
		t.Fatal("guarded client invoked caller's permissive CheckRedirect")
	}
	if targetHits.Load() != 0 {
		t.Fatalf("guarded client hit target %d times, want 0", targetHits.Load())
	}

	// Caller's own client still keeps its original permissive policy.
	resp2, err := permissive.Get(source.URL)
	if err != nil {
		t.Fatalf("permissive Get: %v", err)
	}
	_ = resp2.Body.Close()
	if !callerPolicyCalled.Load() || resp2.StatusCode != http.StatusOK {
		t.Fatalf("caller permissive policy was altered: called=%v status=%d", callerPolicyCalled.Load(), resp2.StatusCode)
	}
}

func TestNewSafeHTTPClientDefaultsAndOptions(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second} {
		c := NewSafeHTTPClient(d)
		if c.Timeout != DefaultHTTPTimeout {
			t.Fatalf("NewSafeHTTPClient(%v).Timeout = %v, want %v", d, c.Timeout, DefaultHTTPTimeout)
		}
		if c.CheckRedirect == nil {
			t.Fatalf("NewSafeHTTPClient(%v) missing CheckRedirect", d)
		}
	}

	// An option attempting to clear CheckRedirect cannot defeat NoRedirectCheck.
	c := NewSafeHTTPClient(12*time.Second, func(cl *http.Client) { cl.CheckRedirect = nil })
	if c.Timeout != 12*time.Second {
		t.Fatalf("Timeout = %v, want 12s", c.Timeout)
	}
	if c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
		t.Fatal("CheckRedirect was not preserved against option overwrite")
	}
}

func TestNewSafeHTTPClientWithProxyURL(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = io.WriteString(w, "via-proxy")
	}))
	defer proxySrv.Close()

	u, err := url.Parse(proxySrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := NewSafeHTTPClient(5*time.Second, WithProxyURL(u))
	resp, err := c.Get("http://upstream.example.invalid/ping")
	if err != nil {
		t.Fatalf("proxied Get: %v", err)
	}
	body, err := ReadBounded(resp.Body, 64)
	_ = resp.Body.Close()
	if err != nil || string(body) != "via-proxy" {
		t.Fatalf("body = %q, err = %v", body, err)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("proxy hits = %d, want 1", proxyHits.Load())
	}

	// Invalid non-nil proxy URL fails closed with zero direct requests.
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	for _, bad := range []*url.URL{
		{Scheme: "ftp", Host: "proxy.example.com:21"},
		{Scheme: "http", Host: ""},
		{Scheme: "", Host: "proxy.example.com:8080"},
	} {
		badClient := NewSafeHTTPClient(5*time.Second, WithProxyURL(bad))
		_, err := badClient.Get(target.URL)
		if !errors.Is(err, ErrInvalidProxy) {
			t.Fatalf("WithProxyURL(%+v): err = %v, want ErrInvalidProxy", bad, err)
		}
	}
	if got := targetHits.Load(); got != 0 {
		t.Fatalf("bad proxy leaked %d direct request(s) to target", got)
	}
}

func TestReadBounded(t *testing.T) {
	t.Run("within and at limit", func(t *testing.T) {
		for _, payload := range []string{"", "abc", "abcd"} {
			got, err := ReadBounded(strings.NewReader(payload), 4)
			if err != nil {
				t.Fatalf("ReadBounded(%q, 4): unexpected err %v", payload, err)
			}
			if string(got) != payload {
				t.Fatalf("ReadBounded(%q, 4) = %q", payload, got)
			}
		}
	})

	t.Run("exceeds limit stops reading promptly", func(t *testing.T) {
		huge := bytes.Repeat([]byte("x"), 1<<20)
		cr := &countingReader{r: bytes.NewReader(huge)}
		got, err := ReadBounded(cr, 1024)
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("err = %v, want ErrResponseTooLarge", err)
		}
		if len(got) != 1024 {
			t.Fatalf("len(got) = %d, want 1024", len(got))
		}
		if cr.read > 1025 {
			t.Fatalf("underlying reader read %d bytes, want at most 1025", cr.read)
		}
	})

	t.Run("zero limit", func(t *testing.T) {
		got, err := ReadBounded(strings.NewReader(""), 0)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty with limit 0: got=%q err=%v", got, err)
		}
		got, err = ReadBounded(strings.NewReader("a"), 0)
		if !errors.Is(err, ErrResponseTooLarge) || len(got) != 0 {
			t.Fatalf("non-empty with limit 0: got=%q err=%v", got, err)
		}
	})

	t.Run("invalid inputs and reader error", func(t *testing.T) {
		if _, err := ReadBounded(nil, 10); err == nil {
			t.Fatal("expected error for nil reader")
		}
		if _, err := ReadBounded(strings.NewReader("ok"), -1); err == nil {
			t.Fatal("expected error for negative limit")
		}
		sentinel := errors.New("boom")
		if _, err := ReadBounded(failingReader{err: sentinel}, 10); !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
	})
}
