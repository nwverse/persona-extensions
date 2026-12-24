package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

type delayedOperationTransport struct {
	base    http.RoundTripper
	started chan struct{}
	once    sync.Once
}

func (t *delayedOperationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/memories") {
		t.once.Do(func() { close(t.started) })
	}
	if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/operations/") {
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		case <-timer.C:
		}
	}
	return t.base.RoundTrip(req)
}

func TestHindsightLiveEntriesDuringSlowRetain(t *testing.T) {
	endpoint := os.Getenv("HINDSIGHT_TEST_URL")
	if endpoint == "" {
		t.Skip("set HINDSIGHT_TEST_URL to the local Hindsight API")
	}
	u, err := url.Parse(endpoint)
	if err != nil || !loopback(u.Hostname()) {
		t.Fatal("integration tests require a numeric loopback endpoint")
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	cfg, err := normalizeConfig(config{Endpoint: endpoint, Enabled: true, AllowWrites: true, OwnerID: "test-owner", DatasetID: "live-concurrency", BankPrefix: "hs-lock-" + hex.EncodeToString(random[:]), TimeoutSeconds: 30}, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fast := &engine{cfg: cfg, client: newClient(cfg, "", nil), dir: dir}
	transport := &delayedOperationTransport{base: http.DefaultTransport, started: make(chan struct{})}
	slowConfigClient := &http.Client{Transport: transport}
	slow := &engine{cfg: cfg, client: newClient(cfg, "", slowConfigClient), dir: dir}
	partition := fixturePartition("live-concurrency")
	bankID, err := fast.bankID(partition)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), time.Minute)
		defer cleanupCancel()
		if err := fast.client.request(cleanupCtx, http.MethodDelete, "/v1/default/banks/"+bankID, nil, nil); err != nil && !missing(err) {
			t.Errorf("cleanup live concurrency bank: %v", err)
		}
	})
	seed := fixtureRetain("live-concurrency", "committed-live", "atlas", "COMMITTED-LIVE-CONCURRENCY", 1)
	retainComplete(t, fast, seed)
	pending := fixtureRetain("live-concurrency", "pending-live", "atlas", "PENDING-LIVE-CONCURRENCY", 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	var retainReceipt receipt
	var retainErr error
	go func() {
		retainReceipt, retainErr = slow.retain(ctx, pending)
		close(done)
	}()
	select {
	case <-transport.started:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("live retain did not reach Hindsight")
	}
	readCtx, readCancel := context.WithTimeout(t.Context(), 5*time.Second)
	startedAt := time.Now()
	entries, err := slow.entries(readCtx, wire.MemoryEntriesParams{Contribution: "memory", Limit: 20, Projects: []string{"atlas"}, Query: "COMMITTED LIVE CONCURRENCY"})
	readCancel()
	if elapsed := time.Since(startedAt); elapsed >= time.Second {
		t.Fatalf("live entries waited for retain polling: %s", elapsed)
	}
	if err != nil || len(entries.Entries) == 0 || entries.Entries[0].Text != seed.Content {
		t.Fatalf("live entries during slow retain: %+v %v", entries, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("live retain did not return after cancellation")
	}
	if retainErr != nil || retainReceipt.Status != "pending" {
		t.Fatalf("live retain receipt: %+v %v", retainReceipt, retainErr)
	}
	t.Logf("live Hindsight entries during delayed retain returned %d committed record(s) in %s without degradation", len(entries.Entries), time.Since(startedAt))
}
