package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

type config struct {
	Endpoint       string `json:"endpoint"`
	Enabled        bool   `json:"enabled"`
	AllowWrites    bool   `json:"allow_writes"`
	OwnerID        string `json:"owner_id"`
	DatasetID      string `json:"dataset_id"`
	BankPrefix     string `json:"bank_prefix"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

const sandboxHost = "host.persona.internal"

var (
	bankPrefixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
	spacePattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	providerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	errNotReady       = &ext.Error{Code: "not_ready", Message: "Hindsight is disabled or awaiting authorization."}
	errBusy           = &ext.Error{Code: "not_ready", Message: "A bank operation is pending. Retry or query its receipt."}
	errConflict       = &ext.Error{Code: "conflict", Message: "The revision, scope, or operation conflicts with the recorded state."}
	errDenied         = &ext.Error{Code: "forbidden", Message: "The request is outside the authorized memory scope."}
)

func invalid(message string) error { return &ext.Error{Code: "invalid", Message: message} }

func loopback(host string) bool {
	// Numeric addresses avoid sending a key to a DNS-rebound localhost alias.
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func localEndpoint(host string) bool {
	return loopback(host) || strings.EqualFold(strings.TrimSuffix(host, "."), sandboxHost)
}

func normalizeConfig(c config, key string) (config, error) {
	if c.BankPrefix == "" {
		c.BankPrefix = "persona"
	}
	if c.DatasetID == "" {
		c.DatasetID = "default"
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 120
	}
	if !bankPrefixPattern.MatchString(c.BankPrefix) || !validCoordinate(c.DatasetID) || c.TimeoutSeconds < 1 || c.TimeoutSeconds > 600 {
		return c, invalid("Invalid bank prefix, dataset, or timeout.")
	}
	if c.Endpoint == "" && !c.Enabled && !c.AllowWrites {
		return c, nil
	}
	u, err := url.Parse(strings.TrimSpace(c.Endpoint))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return c, invalid("Use the Hindsight service origin without credentials, path, query, or fragment.")
	}
	local := localEndpoint(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return c, invalid("Use HTTPS or a numeric loopback HTTP address.")
	}
	if c.Enabled && !validCoordinate(c.OwnerID) {
		return c, invalid("An enabled engine needs an owner namespace.")
	}
	if strings.ContainsAny(key, "\r\n") || strings.TrimSpace(key) != key {
		return c, invalid("Invalid API key format.")
	}
	if c.AllowWrites && !c.Enabled {
		return c, invalid("Enable the memory source before enabling writes.")
	}
	c.Endpoint = strings.TrimRight(u.String(), "/")
	return c, nil
}

type hindsightClient struct {
	base, key string
	http      *http.Client
}

func newClient(c config, key string, client *http.Client) *hindsightClient {
	if client == nil {
		client = &http.Client{}
	}
	copy := *client
	copy.Timeout = time.Duration(c.TimeoutSeconds) * time.Second
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := c.Endpoint
	if u, err := url.Parse(base); err == nil {
		base = dialURL(u, &copy).String()
	}
	return &hindsightClient{base: base, key: key, http: &copy}
}

// dialURL routes a loopback HTTP endpoint through Persona's egress proxy when
// the extension runs in a network sandbox. Go's ProxyFromEnvironment skips
// loopback hosts, so the proxy needs its explicit host alias instead.
func dialURL(u *url.URL, client *http.Client) *url.URL {
	if u == nil || u.Scheme != "http" || !loopback(u.Hostname()) || !clientUsesProxy(client, u) {
		return u
	}
	cp := *u
	if port := u.Port(); port != "" {
		cp.Host = net.JoinHostPort(sandboxHost, port)
	} else {
		cp.Host = sandboxHost
	}
	return &cp
}

func clientUsesProxy(client *http.Client, target *url.URL) bool {
	if client == nil {
		return false
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	tr, ok := transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		return false
	}
	proxy, err := tr.Proxy(req)
	return err == nil && proxy != nil
}

type httpFailure struct{ status int }

func (e *httpFailure) Error() string { return fmt.Sprintf("Hindsight returned HTTP %d.", e.status) }

func missing(err error) bool {
	var failure *httpFailure
	return errors.As(err, &failure) && failure.status == http.StatusNotFound
}

func (c *hindsightClient) request(ctx context.Context, method, path string, body, out any) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return invalid("Invalid Hindsight request.")
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, payload)
	if err != nil {
		return invalid("Invalid Hindsight request.")
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	res, err := c.http.Do(req)
	if err != nil {
		// Do not return URL, headers, provider error bodies, or request content.
		return &ext.Error{Code: "not_ready", Message: "Hindsight is unavailable or timed out."}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &httpFailure{status: res.StatusCode}
	}
	if out == nil {
		return nil
	}
	const maxResponse = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || json.Unmarshal(raw, out) != nil {
		return &ext.Error{Code: "failed", Message: "Invalid or oversized Hindsight response."}
	}
	return nil
}

func (c *hindsightClient) bankIDs(ctx context.Context) ([]string, error) {
	var ids []string
	for offset := 0; ; {
		var page struct {
			Banks []struct {
				ID string `json:"bank_id"`
			} `json:"banks"`
			Total  *int `json:"total"`
			Offset int  `json:"offset"`
		}
		if err := c.request(ctx, http.MethodGet, "/v1/default/banks?"+listQuery(100, offset).Encode(), nil, &page); err != nil {
			return nil, err
		}
		if page.Total == nil || page.Offset != offset || *page.Total > 100000 || offset+len(page.Banks) > *page.Total {
			return nil, errConflict
		}
		for _, bank := range page.Banks {
			if bank.ID == "" {
				return nil, errConflict
			}
			ids = append(ids, bank.ID)
		}
		offset += len(page.Banks)
		if offset == *page.Total {
			return ids, nil
		}
		if len(page.Banks) == 0 {
			return nil, errConflict
		}
	}
}

func digest(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		panic("invalid digest input")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func operationUUID(key string) string {
	sum := sha256.Sum256([]byte(key))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

type providerOperation struct {
	ID     string `json:"operation_id"`
	Status string `json:"status"`
	Child  []struct {
		ID string `json:"operation_id"`
	} `json:"child_operations"`
}

func (c *hindsightClient) operationStatus(ctx context.Context, bankPath, id string) (providerOperation, error) {
	if !providerIDPattern.MatchString(id) {
		return providerOperation{}, invalid("Missing or invalid provider operation ID.")
	}
	var op providerOperation
	if err := c.request(ctx, http.MethodGet, bankPath+"/operations/"+id, nil, &op); err != nil {
		return op, err
	}
	if op.ID != id {
		return op, invalid("Hindsight returned a different operation ID.")
	}
	return op, nil
}

func (c *hindsightClient) waitOperation(ctx context.Context, bankPath, id string) (providerOperation, error) {
	for {
		op, err := c.operationStatus(ctx, bankPath, id)
		if err != nil {
			return op, err
		}
		switch op.Status {
		case "completed":
			return op, nil
		case "pending", "processing":
		case "failed", "cancelled", "not_found":
			return op, &ext.Error{Code: "failed", Message: "The asynchronous operation could not be verified as completed."}
		default:
			return op, invalid("Unknown Hindsight operation status.")
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return op, ctx.Err()
		case <-timer.C:
		}
	}
}
