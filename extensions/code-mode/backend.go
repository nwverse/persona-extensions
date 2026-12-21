package main

import (
	"context"
	"errors"
	"sync"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// HubBackend abstracts the read-only Hub RPC and HTTP methods bridged into the
// code-mode JS sandbox. Only kb.read and todos.read operations are exposed.
type HubBackend interface {
	KBSearch(ctx context.Context, p wire.KBSearchParams) (wire.KBSearchResult, error)
	KBGet(ctx context.Context, p wire.KBGetParams) (wire.KBGetResult, error)
	KBList(ctx context.Context, p wire.KBListParams) (wire.KBListResult, error)
	KBRecent(ctx context.Context, p wire.KBRecentParams) (wire.KBRecentResult, error)
	KBDay(ctx context.Context, p wire.KBDayParams) (wire.KBDayResult, error)
	KBOwner(ctx context.Context) (wire.KBOwner, error)

	ListTodos(ctx context.Context, opts ext.ListTodosOptions) (ext.TodoListResult, error)
	GetTodo(ctx context.Context, id string) (ext.TodoDetail, error)
}

// liveBackend delegates read-only calls to the Persona Hub RPC and HTTP APIs.
type liveBackend struct {
	mu      sync.RWMutex
	hub     *ext.Hub
	http    *ext.HubHTTPClient
	httpErr error
}

func (b *liveBackend) attach(init *ext.Init, hub *ext.Hub) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hub = hub
	if init != nil {
		b.http, b.httpErr = init.HubHTTPClient()
	} else if hub != nil {
		b.http, b.httpErr = hub.HTTPClient()
	}
}

func (b *liveBackend) getHub() (*ext.Hub, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.hub == nil {
		return nil, errors.New("hub RPC client is not initialized")
	}
	return b.hub, nil
}

func (b *liveBackend) getHTTP() (*ext.HubHTTPClient, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.http != nil {
		return b.http, nil
	}
	if b.httpErr != nil {
		return nil, b.httpErr
	}
	return nil, errors.New("hub HTTP client is not initialized")
}

func (b *liveBackend) KBSearch(ctx context.Context, p wire.KBSearchParams) (wire.KBSearchResult, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBSearchResult{}, err
	}
	return hub.KBSearch(ctx, p)
}

func (b *liveBackend) KBGet(ctx context.Context, p wire.KBGetParams) (wire.KBGetResult, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBGetResult{}, err
	}
	return hub.KBGet(ctx, p)
}

func (b *liveBackend) KBList(ctx context.Context, p wire.KBListParams) (wire.KBListResult, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBListResult{}, err
	}
	return hub.KBList(ctx, p)
}

func (b *liveBackend) KBRecent(ctx context.Context, p wire.KBRecentParams) (wire.KBRecentResult, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBRecentResult{}, err
	}
	return hub.KBRecent(ctx, p)
}

func (b *liveBackend) KBDay(ctx context.Context, p wire.KBDayParams) (wire.KBDayResult, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBDayResult{}, err
	}
	return hub.KBDay(ctx, p)
}

func (b *liveBackend) KBOwner(ctx context.Context) (wire.KBOwner, error) {
	hub, err := b.getHub()
	if err != nil {
		return wire.KBOwner{}, err
	}
	return hub.KBOwner(ctx)
}

func (b *liveBackend) ListTodos(ctx context.Context, opts ext.ListTodosOptions) (ext.TodoListResult, error) {
	client, err := b.getHTTP()
	if err != nil {
		return ext.TodoListResult{}, err
	}
	return client.ListTodos(ctx, opts)
}

func (b *liveBackend) GetTodo(ctx context.Context, id string) (ext.TodoDetail, error) {
	client, err := b.getHTTP()
	if err != nil {
		return ext.TodoDetail{}, err
	}
	return client.GetTodo(ctx, id)
}
