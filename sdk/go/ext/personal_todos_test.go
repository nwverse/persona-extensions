package ext

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListPersonalTodoItemsFullDecodeAndErrors(t *testing.T) {
	base := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	doneAt := base.Add(time.Hour)
	dueAt := base.Add(2 * time.Hour)
	remindAt := base.Add(30 * time.Minute)
	remindedAt := base.Add(35 * time.Minute)
	someday := base.Add(48 * time.Hour)
	restored := base.Add(15 * time.Minute)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != personalTodoItemsPath {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer pext_fixture" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{{
				"id":                "pt_full",
				"title":             "Prepare trip",
				"notes":             "Pack passport",
				"created_at":        base,
				"updated_at":        base,
				"done_at":           doneAt,
				"due_at":            dueAt,
				"due_date":          "2026-12-20",
				"remind_at":         remindAt,
				"reminded_at":       remindedAt,
				"priority":          "p1",
				"someday_until":     someday,
				"restored_at":       restored,
				"schedule_only":     true,
				"section":           "travel",
				"checklist":         []map[string]any{{"id": "s1", "title": "Passport", "done": true}},
				"handoffs":          []map[string]any{{"id": "h1"}},
				"linked_tasks":      []string{"task_1"},
				"material_receipts": []map[string]any{{"ref": "r1"}},
			}},
			"due": map[string]any{"overdue": 0, "today": 1},
		})
	}))
	defer srv.Close()

	c, err := NewHubHTTPClient(srv.URL, "pext_fixture")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.ListPersonalTodoItems(context.Background())
	if err != nil {
		t.Fatalf("ListPersonalTodoItems: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(res.Items))
	}
	it := res.Items[0]
	if it.ID != "pt_full" || it.Title != "Prepare trip" || it.Notes != "Pack passport" ||
		!it.CreatedAt.Equal(base) || !it.UpdatedAt.Equal(base) ||
		it.DoneAt == nil || !it.DoneAt.Equal(doneAt) ||
		it.DueAt == nil || !it.DueAt.Equal(dueAt) ||
		it.DueDate != "2026-12-20" ||
		it.RemindAt == nil || !it.RemindAt.Equal(remindAt) ||
		it.RemindedAt == nil || !it.RemindedAt.Equal(remindedAt) ||
		it.Priority != "p1" ||
		it.SomedayUntil == nil || !it.SomedayUntil.Equal(someday) ||
		it.RestoredAt == nil || !it.RestoredAt.Equal(restored) ||
		!it.ScheduleOnly || it.Section != "travel" {
		t.Fatalf("decoded item mismatch: %+v", it)
	}
	if len(it.Checklist) == 0 || len(it.Handoffs) == 0 || len(it.LinkedTasks) == 0 || len(it.MaterialReceipts) == 0 || len(res.Due) == 0 {
		t.Fatalf("raw JSON fields missing: item=%+v due=%s", it, res.Due)
	}

	// Error propagation: HTTP 403 HubHTTPError and canceled context.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"permission_denied","error":"missing todos.read"}`)
	}))
	defer errSrv.Close()
	errClient, _ := NewHubHTTPClient(errSrv.URL, "pext_fixture")
	_, err = errClient.ListPersonalTodoItems(context.Background())
	var httpErr *HubHTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusForbidden || httpErr.Code != "permission_denied" {
		t.Fatalf("ListPersonalTodoItems 403 = %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := errClient.ListPersonalTodoItems(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListPersonalTodoItems = %v, want context.Canceled", err)
	}
}

func TestPersonalTodoItemIDValidationAndEscaping(t *testing.T) {
	requests := 0
	var gotEscapedPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		gotEscapedPaths = append(gotEscapedPaths, r.Method+" "+r.URL.EscapedPath())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"item":{"id":"pt/1 a#b","title":"Escaped"}}`)
	}))
	defer srv.Close()

	c, err := NewHubHTTPClient(srv.URL, "pext_fixture")
	if err != nil {
		t.Fatal(err)
	}

	for _, badID := range []string{"", "   ", ".", ".."} {
		if _, err := c.GetPersonalTodoItem(context.Background(), badID); err == nil {
			t.Errorf("GetPersonalTodoItem(%q) succeeded, want error", badID)
		}
		if _, err := c.UpdatePersonalTodoItem(context.Background(), badID, UpdatePersonalTodoItemRequest{}); err == nil {
			t.Errorf("UpdatePersonalTodoItem(%q) succeeded, want error", badID)
		}
	}
	if requests != 0 {
		t.Fatalf("invalid IDs sent %d HTTP requests, want 0", requests)
	}

	if item, err := c.GetPersonalTodoItem(context.Background(), "pt/1 a#b"); err != nil || item.Title != "Escaped" {
		t.Fatalf("GetPersonalTodoItem escaped = %+v, %v", item, err)
	}
	if item, err := c.UpdatePersonalTodoItem(context.Background(), "pt/1 a#b", UpdatePersonalTodoItemRequest{}); err != nil || item.Title != "Escaped" {
		t.Fatalf("UpdatePersonalTodoItem escaped = %+v, %v", item, err)
	}
	wantPaths := []string{
		"GET " + personalTodoItemsPath + "/pt%2F1%20a%23b",
		"PATCH " + personalTodoItemsPath + "/pt%2F1%20a%23b",
	}
	if len(gotEscapedPaths) != len(wantPaths) || gotEscapedPaths[0] != wantPaths[0] || gotEscapedPaths[1] != wantPaths[1] {
		t.Fatalf("escaped paths = %v, want %v", gotEscapedPaths, wantPaths)
	}
}

func TestPersonalTodoItemMissingEnvelopeAndHTTPErrors(t *testing.T) {
	bodies := []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"null item", `{"item":null}`},
	}
	for _, tc := range bodies {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c, _ := NewHubHTTPClient(srv.URL, "pext_fixture")

			if _, err := c.GetPersonalTodoItem(context.Background(), "pt_1"); err == nil || !strings.Contains(err.Error(), "missing personal todo item") {
				t.Fatalf("GetPersonalTodoItem(%s) err = %v", tc.name, err)
			}
			if _, err := c.CreatePersonalTodoItem(context.Background(), CreatePersonalTodoItemRequest{Title: "x"}); err == nil || !strings.Contains(err.Error(), "missing personal todo item") {
				t.Fatalf("CreatePersonalTodoItem(%s) err = %v", tc.name, err)
			}
			if _, err := c.UpdatePersonalTodoItem(context.Background(), "pt_1", UpdatePersonalTodoItemRequest{}); err == nil || !strings.Contains(err.Error(), "missing personal todo item") {
				t.Fatalf("UpdatePersonalTodoItem(%s) err = %v", tc.name, err)
			}
		})
	}

	// Non-2xx status propagates as *HubHTTPError for Get, Create, Update.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":"invalid","error":"title is required"}`)
	}))
	defer errSrv.Close()
	c, _ := NewHubHTTPClient(errSrv.URL, "pext_fixture")

	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"get", func() error { _, err := c.GetPersonalTodoItem(context.Background(), "pt_1"); return err }},
		{"create", func() error {
			_, err := c.CreatePersonalTodoItem(context.Background(), CreatePersonalTodoItemRequest{})
			return err
		}},
		{"update", func() error {
			_, err := c.UpdatePersonalTodoItem(context.Background(), "pt_1", UpdatePersonalTodoItemRequest{})
			return err
		}},
	} {
		var httpErr *HubHTTPError
		if err := tc.call(); !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadRequest || httpErr.Code != "invalid" {
			t.Fatalf("%s error = %v, want 400 invalid HubHTTPError", tc.name, err)
		}
	}
}

func TestCreateAndUpdatePersonalTodoItemFieldSerialization(t *testing.T) {
	dueAt := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	remindAt := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	priority := "medium"
	section := "home"

	emptyStr := ""
	doneFalse := false
	emptyChecklist := []PersonalTodoStep{}

	tests := []struct {
		name     string
		wantJSON string
		call     func(*HubHTTPClient) error
	}{
		{
			name:     "create minimal omits optional fields",
			wantJSON: `{"title":"Minimal"}`,
			call: func(c *HubHTTPClient) error {
				_, err := c.CreatePersonalTodoItem(context.Background(), CreatePersonalTodoItemRequest{Title: "Minimal"})
				return err
			},
		},
		{
			name: "create full maps all calendar and checklist fields",
			wantJSON: `{
				"title":"Full",
				"notes":"Details",
				"due_at":"2026-12-24T10:00:00Z",
				"due_date":"2026-12-24",
				"remind_at":"2026-12-24T09:30:00Z",
				"priority":"medium",
				"section":"home",
				"checklist":[{"id":"step_1","title":"Check","done":true}]
			}`,
			call: func(c *HubHTTPClient) error {
				_, err := c.CreatePersonalTodoItem(context.Background(), CreatePersonalTodoItemRequest{
					Title:     "Full",
					Notes:     "Details",
					DueAt:     &dueAt,
					DueDate:   "2026-12-24",
					RemindAt:  &remindAt,
					Priority:  &priority,
					Section:   &section,
					Checklist: []PersonalTodoStep{{ID: "step_1", Title: "Check", Done: true}},
				})
				return err
			},
		},
		{
			name:     "update empty request omits all nil pointers",
			wantJSON: `{}`,
			call: func(c *HubHTTPClient) error {
				_, err := c.UpdatePersonalTodoItem(context.Background(), "pt_1", UpdatePersonalTodoItemRequest{})
				return err
			},
		},
		{
			name: "update explicit clear values and false done are serialized",
			wantJSON: `{
				"notes":"",
				"done":false,
				"due_at":"",
				"due_date":"",
				"remind_at":"",
				"priority":"",
				"section":"",
				"checklist":[]
			}`,
			call: func(c *HubHTTPClient) error {
				_, err := c.UpdatePersonalTodoItem(context.Background(), "pt_1", UpdatePersonalTodoItemRequest{
					Notes:     &emptyStr,
					Done:      &doneFalse,
					DueAt:     &emptyStr,
					DueDate:   &emptyStr,
					RemindAt:  &emptyStr,
					Priority:  &emptyStr,
					Section:   &emptyStr,
					Checklist: &emptyChecklist,
				})
				return err
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assertJSONRequestBody(t, r, tc.wantJSON)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"item":{"id":"pt_1","title":"ok"}}`)
			}))
			defer srv.Close()
			c, _ := NewHubHTTPClient(srv.URL, "pext_fixture")
			if err := tc.call(c); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
		})
	}
}
