package kbsrc

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestMapReadErr078(t *testing.T) {
	refusals := []string{"bad_request", "forbidden", "refused", "conversation_deleted", wire.ErrorCodePermissionDenied}
	for _, code := range refusals {
		err := mapReadErr(&ext.Error{Code: code, Message: "platform refused read"})
		if !errors.Is(err, ErrReadRefused) {
			t.Errorf("code %q: got %v, want ErrReadRefused", code, err)
		}
	}

	if err := mapReadErr(&ext.Error{Code: wire.KBErrorCodeNotFound, Message: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("not_found: got %v, want ErrNotFound", err)
	}

	nonRefusals := []error{
		context.DeadlineExceeded,
		context.Canceled,
		io.EOF,
		ext.ErrClosed,
		&ext.Error{Code: "unavailable", Message: "temporary outage"},
		&ext.Error{Code: "rate_limited", Message: "slow down"},
		&ext.Error{Message: "generic failure without code"},
	}
	for _, raw := range nonRefusals {
		err := mapReadErr(raw)
		if errors.Is(err, ErrReadRefused) {
			t.Errorf("non-refusal %v must NOT map to ErrReadRefused: %v", raw, err)
		}
	}
}
