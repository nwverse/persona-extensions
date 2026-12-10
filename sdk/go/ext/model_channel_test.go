package ext

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestModelChannelDescribeAndChanged(t *testing.T) {
	var hubRef *Hub
	c := start(t, Program{
		ID:      "example-gw",
		Version: "1.0.0",
		ModelChannels: map[string]ModelChannelDescriber{
			"main": func(_ context.Context, req wire.ModelChannelDescribeParams) (wire.ModelChannelSpec, error) {
				if req.KnownEtag == "etag-v1" {
					return wire.ModelChannelSpec{State: wire.ModelChannelSpecStateUnchanged}, nil
				}
				return wire.ModelChannelSpec{
					State:       wire.ModelChannelSpecStateReady,
					Etag:        "etag-v1",
					DisplayName: "Main Gateway",
					BaseURL:     "https://gw.example.com",
					Auth:        wire.ModelChannelAuthModeAPIKey,
					Endpoints: []wire.ModelChannelEndpointSpec{
						{Protocol: wire.ModelChannelProtocolAnthropicMessages, API: true},
						{Protocol: wire.ModelChannelProtocolGeminiNative},
					},
				}, nil
			},
		},
		Init: func(_ context.Context, _ *Init, h *Hub) (map[string]any, error) {
			hubRef = h
			return nil, nil
		},
	})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	resp := c.call("model_channel.describe", wire.ModelChannelDescribeParams{Contribution: "main", Channel: "gw"})
	var got wire.ModelChannelSpec
	if resp.Error != nil || json.Unmarshal(resp.Result, &got) != nil {
		t.Fatalf("describe failed: res=%s err=%+v", resp.Result, resp.Error)
	}
	if got.State != wire.ModelChannelSpecStateReady || got.Etag != "etag-v1" || len(got.Endpoints) != 2 || !got.Endpoints[0].API {
		t.Fatalf("unexpected spec: %+v", got)
	}

	resp = c.call("model_channel.describe", wire.ModelChannelDescribeParams{Contribution: "main", KnownEtag: "etag-v1"})
	var unchanged wire.ModelChannelSpec
	if resp.Error != nil || json.Unmarshal(resp.Result, &unchanged) != nil || unchanged.State != wire.ModelChannelSpecStateUnchanged {
		t.Fatalf("unchanged failed: res=%s err=%+v", resp.Result, resp.Error)
	}

	if resp := c.call("model_channel.describe", wire.ModelChannelDescribeParams{Contribution: "missing"}); resp.Error == nil || resp.Error.Code != wire.ErrorCodeNoContribution {
		t.Fatalf("missing contribution = %+v", resp)
	}

	notifyErr := make(chan error, 1)
	go func() {
		notifyErr <- hubRef.ModelChannelChanged("main", "config_updated")
	}()
	if !c.out.Scan() {
		t.Fatal("expected model_channel.changed notification frame")
	}
	if err := <-notifyErr; err != nil {
		t.Fatalf("ModelChannelChanged: %v", err)
	}
	var ev frame
	if err := json.Unmarshal(c.out.Bytes(), &ev); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if ev.Event != "model_channel.changed" {
		t.Fatalf("event = %q, want model_channel.changed", ev.Event)
	}
	var payload wire.ModelChannelChangedEvent
	if err := json.Unmarshal(ev.Params, &payload); err != nil || payload.Contribution != "main" || payload.Reason != "config_updated" {
		t.Fatalf("unexpected notification payload: %s (%v)", ev.Params, err)
	}
}
