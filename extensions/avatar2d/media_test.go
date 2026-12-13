package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	lk "github.com/livekit/server-sdk-go/v2"
	"golang.org/x/time/rate"
)

func TestSessionControlsAndClear(t *testing.T) {
	svc := testService(t)
	ch := svc.active.Load()
	v, err := ch.view(160, 240)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{ctx: ctx, cancel: cancel, stats: &svc.stats, started: time.Now(), onVariant: svc.variantChanged, limiter: rate.NewLimiter(10, 10)}
	s.current.Store(v)
	sender := "speaker"
	s.agent.Store(&sender)
	var events []string
	p := newPlayer(s, func(method, payload string) { events = append(events, method+payload) })
	s.queue = []*segment{{pcm: make([]int16, samples*3), changed: time.Now(), end: true}}
	p.frame()
	if !p.active || p.played != samples {
		t.Fatal("playback did not begin")
	}
	if _, err := s.interrupt(lk.RpcInvocationData{CallerIdentity: "other"}); err == nil {
		t.Fatal("cleared by another participant")
	}
	rpc := func(who, payload string, variant bool) Doc {
		t.Helper()
		answer, e := s.rpc(variant)(lk.RpcInvocationData{CallerIdentity: who, Payload: payload})
		var reply Doc
		if e != nil || json.Unmarshal([]byte(answer), &reply) != nil {
			t.Fatal("RPC response", e)
		}
		return reply
	}
	if rpc("other", `{"name":"smile"}`, false)["ok"] != false {
		t.Fatal("unauthorized expression")
	}
	if rpc(sender, `{"name":"missing"}`, false)["error"] != "unknown_expression" {
		t.Fatal("unknown expression")
	}
	// A stream trailer can arrive just before the clear RPC, with all
	// currently available PCM already played.
	s.queue[0].pcm = s.queue[0].pcm[:samples]
	s.queue[0].closedAt = time.Now()
	p.frame()
	if len(events) != 1 {
		t.Fatal("trailer preempted the interruption", events)
	}
	if _, err = s.interrupt(lk.RpcInvocationData{CallerIdentity: sender}); err != nil {
		t.Fatal(err)
	}
	p.frame()
	if p.active || len(events) != 2 || !strings.Contains(events[1], `"interrupted":true`) {
		t.Fatal(events)
	}
	result := rpc(sender, `{"variant":"night","transition_ms":400}`, true)
	if result["poster"] != v.poster(1).etag || ch.variant.Load() != 1 {
		t.Fatal(result)
	}
	for range 13 {
		p.frame()
	}
	if p.anim.VariantAtEnd() != 1 {
		t.Fatal("variant not applied")
	}
	svc.readHistory()
	svc.record(s.report("ended"))
	other := &service{app: svc.app}
	other.readHistory()
	hist := other.history(2)
	if len(hist) != 1 || hist[0]["variant_rpc"] != 1. || hist[0]["clears"] != 1. || hist[0]["speech_frames"] != 1. {
		t.Fatalf("missing call stats: %v", hist)
	}
}
func TestProxyLaunchValidation(t *testing.T) {
	s := testService(t)
	mux := s.app.routes(true)
	for _, tc := range []struct {
		role, body string
		code       int
	}{{"read", `{}`, 403}, {"full", `{"room_name":"room","url":"ws://127.0.0.1:1"}`, 400}, {"full", `{"room_name":"room","url":"ws://127.0.0.1:1","token":"test-only","avatar_id":"absent"}`, 404}} {
		r := httptest.NewRequest("POST", "/launch?token=test-only", strings.NewReader(tc.body))
		r.Header.Set("X-Persona-Role", tc.role)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code, tc.code)
		}
	}
}
