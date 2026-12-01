package ext

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

type fakeAuth struct {
	in     bool
	lastCB string
}

func (f *fakeAuth) Status(context.Context) (wire.AuthStatus, error) {
	if f.in {
		return wire.AuthStatus{State: "signed_in", Account: "me"}, nil
	}
	return wire.AuthStatus{State: "signed_out"}, nil
}

func (f *fakeAuth) Step(ctx context.Context, step string, values map[string]string) (wire.AuthPrompt, error) {
	f.lastCB = AuthCallbackURL(ctx)
	if step == "" {
		if f.lastCB != "" {
			return wire.AuthPrompt{
				Step:  "oauth",
				Kind:  wire.AuthPromptKindLoopbackOauth,
				URL:   "https://accounts.example.com/authorize?redirect_uri=" + f.lastCB,
				State: "csrf-state-1",
			}, nil
		}
		return wire.AuthPrompt{Step: "code", Fields: []wire.AuthField{{Name: "code", Label: "验证码"}}}, nil
	}
	if values["code"] != "42" {
		return wire.AuthPrompt{Step: "code", Error: "不对"}, nil
	}
	f.in = true
	return wire.AuthPrompt{Done: true, Account: "me"}, nil
}

func (f *fakeAuth) Logout(ctx context.Context) (wire.AuthStatus, error) {
	f.in = false
	return f.Status(ctx)
}

type fakeParamsAuth struct {
	fakeAuth
	gotParams wire.AuthStepParams
	gotCtxCB  string
}

func (f *fakeParamsAuth) StepParams(ctx context.Context, params wire.AuthStepParams) (wire.AuthPrompt, error) {
	f.gotParams = params
	f.gotCtxCB = AuthCallbackURL(ctx)
	return wire.AuthPrompt{
		Step:  "oauth",
		Kind:  wire.AuthPromptKindLoopbackOauth,
		URL:   "https://accounts.example.com/authorize",
		State: "csrf-state-2",
	}, nil
}

func TestAuthHandler(t *testing.T) {
	ctx := context.Background()
	fa := &fakeAuth{}
	h := AuthHandler(fa)
	out, err := h(ctx, "step", json.RawMessage(`{"step": ""}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := out.(wire.AuthPrompt); p.Step != "code" || len(p.Fields) != 1 || fa.lastCB != "" {
		t.Fatal(p)
	}
	out, err = h(ctx, "step", json.RawMessage(`{"step": "", "callback_url": "http://127.0.0.1:43210/callback"}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := out.(wire.AuthPrompt); p.Kind != wire.AuthPromptKindLoopbackOauth || p.State != "csrf-state-1" || fa.lastCB != "http://127.0.0.1:43210/callback" {
		t.Fatalf("loopback prompt: %+v, lastCB=%q", p, fa.lastCB)
	}
	out, err = h(ctx, "step", json.RawMessage(`{"step": "code", "values": {"code": "42"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := out.(wire.AuthPrompt); !p.Done {
		t.Fatal(p)
	}
	if out, _ := h(ctx, "status", nil); out.(wire.AuthStatus).State != "signed_in" {
		t.Fatal(out)
	}
	if out, _ := h(ctx, "logout", nil); out.(wire.AuthStatus).State != "signed_out" {
		t.Fatal(out)
	}
	if _, err := h(ctx, "nope", nil); err == nil {
		t.Fatal("unknown method")
	}
}

func TestAuthHandlerWithParams(t *testing.T) {
	fa := &fakeParamsAuth{}
	h := AuthHandler(fa)
	out, err := h(context.Background(), "step", json.RawMessage(`{"step": "", "callback_url": "http://localhost:43211/callback"}`))
	if err != nil {
		t.Fatal(err)
	}
	p := out.(wire.AuthPrompt)
	if p.Kind != wire.AuthPromptKindLoopbackOauth || p.State != "csrf-state-2" {
		t.Fatalf("unexpected prompt: %+v", p)
	}
	if fa.gotParams.CallbackURL != "http://localhost:43211/callback" || fa.gotCtxCB != "http://localhost:43211/callback" {
		t.Fatalf("callback not propagated: params=%+v ctx=%q", fa.gotParams, fa.gotCtxCB)
	}
	if AuthCallbackURL(context.Background()) != "" || AuthCallbackURL(nil) != "" {
		t.Fatal("empty context must return empty callback url")
	}
}
