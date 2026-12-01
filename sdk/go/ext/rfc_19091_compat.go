package ext

import (
	"context"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Temporary RFC compatibility layer for upstream Draft PR nwverse/persona#19091.
// Remove this file and re-run scripts/gen/sync-sdk.sh once #19091 merges to main.

// DeviceRelayDevices lists online paired full-access devices advertising a named relay channel.
func (h *Hub) DeviceRelayDevices(ctx context.Context, p wire.DeviceRelayDevicesParams) (wire.DeviceRelayDevicesResult, error) {
	return callHub[wire.DeviceRelayDevicesResult](ctx, h, "device.relay.devices", p)
}

// DeviceRelayCall relays one opaque JSON payload to a specific paired device on a named channel.
func (h *Hub) DeviceRelayCall(ctx context.Context, p wire.DeviceRelayCallParams) (wire.DeviceRelayCallResult, error) {
	return callHub[wire.DeviceRelayCallResult](ctx, h, "device.relay.call", p)
}

// DeviceRelayCancel cancels an in-flight relay call started by this extension on a named channel.
func (h *Hub) DeviceRelayCancel(ctx context.Context, p wire.DeviceRelayCancelParams) (wire.DeviceRelayCancelResult, error) {
	return callHub[wire.DeviceRelayCancelResult](ctx, h, "device.relay.cancel", p)
}
