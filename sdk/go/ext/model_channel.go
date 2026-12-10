package ext

import (
	"context"
	"encoding/json"

	"github.com/nwverse/persona/sdk/go/wire"
)

// ModelChannelNamespace is the model_channels extension point's namespace: the hub calls model_channel.describe and
// listens for model_channel.changed notifications.
const ModelChannelNamespace = "model_channel"

// ModelChannelDescriber answers model_channel.describe for one declared model_channels contribution.
type ModelChannelDescriber func(ctx context.Context, params wire.ModelChannelDescribeParams) (wire.ModelChannelSpec, error)

// ModelChannelChanged notifies the hub that a live model channel's configuration or upstream models changed.
func (h *Hub) ModelChannelChanged(contribution, reason string) error {
	return h.Notify(ModelChannelNamespace+".changed", wire.ModelChannelChangedEvent{
		Contribution: wire.ModelChannelContributionID(contribution),
		Reason:       reason,
	})
}

func (s *server) describeModelChannel(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "describe" {
		return nil, UnknownMethod(ModelChannelNamespace + "." + method)
	}
	var req wire.ModelChannelDescribeParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, &Error{Code: "invalid", Message: err.Error()}
	}
	fn := s.prog.ModelChannels[req.Contribution.String()]
	if fn == nil {
		return nil, NoContribution(req.Contribution.String())
	}
	return fn(ctx, req)
}
