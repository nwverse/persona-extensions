package voice

import (
	"context"
	"net"
	"sync"

	"github.com/coder/websocket"
)

// fakeLink is an upstream socket that takes everything and says only what a test puts in out (nil: nothing), for the
// tests that need a session up without a service (the built-in's tests used the fake dialect's stand-in under this
// name; the package has no fake dialect).
type fakeLink struct {
	once   sync.Once
	closed chan struct{}
	out    chan []byte
}

func newFakeLink() *fakeLink { return &fakeLink{closed: make(chan struct{})} }

func (f *fakeLink) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case b := <-f.out:
		return websocket.MessageText, b, nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-f.closed:
		return 0, nil, net.ErrClosed
	}
}

func (f *fakeLink) Write(context.Context, websocket.MessageType, []byte) error {
	select {
	case <-f.closed:
		return net.ErrClosed
	default:
		return nil
	}
}

func (f *fakeLink) Close(websocket.StatusCode, string) error { return f.CloseNow() }

func (f *fakeLink) CloseNow() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}
