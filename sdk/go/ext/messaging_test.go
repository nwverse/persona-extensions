package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

type minimalMessagingProvider struct {
	conversations []wire.MessagingConversation
	messages      map[string][]wire.MessagingMessage
}

func (p *minimalMessagingProvider) Status(context.Context, string) (wire.MessagingStatus, error) {
	return wire.MessagingStatus{Configured: true, Connected: true, SignedIn: true, Name: "Community DM"}, nil
}

func (p *minimalMessagingProvider) Conversations(context.Context, MessagingConversationsRequest) (wire.MessagingConversationPage, error) {
	return wire.MessagingConversationPage{Conversations: p.conversations}, nil
}

func (p *minimalMessagingProvider) Messages(_ context.Context, req MessagingMessagesRequest) (wire.MessagingMessagePage, error) {
	return wire.MessagingMessagePage{Messages: p.messages[req.ConversationID], HasOlder: false}, nil
}

type fullMessagingProvider struct {
	minimalMessagingProvider
	sent     []wire.MessagingOutgoing
	readPos  string
	accounts []wire.MessagingAccount
}

func (p *fullMessagingProvider) Me(_ context.Context, account string) (wire.MessagingMe, error) {
	return wire.MessagingMe{Account: account, UserID: "u_self", Name: "Self"}, nil
}

func (p *fullMessagingProvider) Send(_ context.Context, _, _ string, out wire.MessagingOutgoing) (wire.MessagingSendReceipt, error) {
	p.sent = append(p.sent, out)
	return wire.MessagingSendReceipt{MessageID: "msg_101"}, nil
}

func (p *fullMessagingProvider) MarkRead(_ context.Context, _, _ string, report wire.MessagingReadReport) error {
	p.readPos = report.Position
	return nil
}

func (p *fullMessagingProvider) Pinned(context.Context, string) (wire.MessagingConversationPage, error) {
	return wire.MessagingConversationPage{Conversations: p.conversations[:1]}, nil
}

func (p *fullMessagingProvider) Accounts(context.Context) (wire.MessagingAccounts, error) {
	return wire.MessagingAccounts{Accounts: p.accounts, Default: "primary"}, nil
}

func (p *fullMessagingProvider) ServeMedia(w http.ResponseWriter, _ *http.Request, _, key string) {
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("media:" + key))
}

func TestMessagingMinimalReadOnlyProvider(t *testing.T) {
	p := &minimalMessagingProvider{
		conversations: []wire.MessagingConversation{
			{ID: "dm_1", Name: "Alex", Kind: wire.MessagingConversationKindDirect, Unread: 2, Preview: "Hello there"},
		},
		messages: map[string][]wire.MessagingMessage{
			"dm_1": {
				{
					ID:       "m1",
					Position: "1",
					Sender:   wire.MessagingPerson{Name: "Alex"},
					Mine:     false,
					Parts:    []wire.MessagingPart{{Kind: "text", Text: "Hello there"}},
					Text:     "Hello there",
				},
			},
		},
	}

	caps := MessagingCapabilities(p)
	if !slices.Equal(caps, []string{wire.MessagingCapabilityReadOnly}) {
		t.Fatalf("capabilities = %v, want [read_only]", caps)
	}

	mux := http.NewServeMux()
	MountMessaging(mux, "community_dm", p)

	// Required minimal routes validate against messaging.schema.json.
	for _, tc := range []struct {
		path   string
		schema string
	}{
		{"/api/v1/messaging/community_dm/status", "MessagingStatus"},
		{"/api/v1/messaging/community_dm/conversations", "MessagingConversationPage"},
		{"/api/v1/messaging/community_dm/conversations/dm_1/messages", "MessagingMessagePage"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", tc.path, rec.Code, rec.Body.String())
		}
		if err := wire.ValidateJSON(tc.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("GET %s failed %s validation: %v", tc.path, tc.schema, err)
		}
	}

	// Optional unimplemented routes return 501 unsupported.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/messaging/community_dm/conversations/dm_1/messages", `{"client_id":"12345678-1234-1234-1234-1234567890ab","text":"hi"}`},
		{http.MethodPost, "/api/v1/messaging/community_dm/conversations/dm_1/read", `{"position":"1"}`},
		{http.MethodGet, "/api/v1/messaging/community_dm/pinned", ""},
		{http.MethodGet, "/api/v1/messaging/community_dm/accounts", ""},
		{http.MethodGet, "/api/v1/messaging/community_dm/me", ""},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("%s %s = %d, want 501", tc.method, tc.path, rec.Code)
		}
		var errBody map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["code"] != "unsupported" {
			t.Fatalf("%s %s body = %s, want code=unsupported", tc.method, tc.path, rec.Body.String())
		}
	}
}

func TestMessagingFullProvider(t *testing.T) {
	p := &fullMessagingProvider{
		minimalMessagingProvider: minimalMessagingProvider{
			conversations: []wire.MessagingConversation{
				{ID: "room_1", Name: "Design", Kind: wire.MessagingConversationKindGroup, Unread: 0, Preview: "Shipped"},
			},
		},
		accounts: []wire.MessagingAccount{
			{ID: "primary", Name: "Work", SignedIn: true},
		},
	}

	caps := MessagingCapabilities(p)
	wantCaps := []string{
		wire.MessagingCapabilitySend,
		wire.MessagingCapabilityRead,
		wire.MessagingCapabilityAccounts,
		wire.MessagingCapabilityPinned,
	}
	if !slices.Equal(caps, wantCaps) {
		t.Fatalf("capabilities = %v, want %v", caps, wantCaps)
	}

	h := MessagingHandler("work_chat", p)

	// POST send
	sendBody := `{"client_id":"12345678-1234-1234-1234-1234567890ab","text":"hello"}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/messaging/work_chat/conversations/room_1/messages?account=primary", bytes.NewBufferString(sendBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST send = %d: %s", rec.Code, rec.Body.String())
	}
	if err := wire.ValidateJSON("MessagingSendReceipt", rec.Body.Bytes()); err != nil {
		t.Fatalf("send receipt invalid: %v", err)
	}
	if len(p.sent) != 1 || p.sent[0].Text != "hello" {
		t.Fatalf("sent = %+v", p.sent)
	}

	// POST read
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/messaging/work_chat/conversations/room_1/read", bytes.NewBufferString(`{"position":"42"}`)))
	if rec.Code != http.StatusOK || p.readPos != "42" {
		t.Fatalf("POST read = %d, pos=%q", rec.Code, p.readPos)
	}

	// GET pinned, accounts, me, media
	for _, tc := range []struct {
		path   string
		schema string
	}{
		{"/api/v1/messaging/work_chat/pinned", "MessagingConversationPage"},
		{"/api/v1/messaging/work_chat/accounts", "MessagingAccounts"},
		{"/api/v1/messaging/work_chat/me?account=primary", "MessagingMe"},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", tc.path, rec.Code, rec.Body.String())
		}
		if err := wire.ValidateJSON(tc.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("GET %s failed %s validation: %v", tc.path, tc.schema, err)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/messaging/work_chat/media/avatar.png", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "media:avatar.png" {
		t.Fatalf("GET media = %d %q", rec.Code, rec.Body.String())
	}
}
