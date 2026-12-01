package wire

import (
	"encoding/json"
	"time"
)

// Temporary RFC compatibility layer for upstream Draft PR nwverse/persona#19091
// (generic device.relay:<channel> RPCs and multimodal image parts in model.complete).
// Remove this file and re-run scripts/gen/sync-sdk.sh once #19091 merges to main.

// ViewerDeviceID is the authenticated viewing device credential id when known (RFC #19091 compat).
type ViewerDeviceID string

func (v ViewerDeviceID) String() string { return string(v) }

const ModelErrorCodeImageInputUnsupported = "image_input_unsupported"

// ModelContentPartType is the kind of a structured content block in a ModelMessage.
type ModelContentPartType string

const (
	ModelContentPartTypeText  ModelContentPartType = "text"
	ModelContentPartTypeImage ModelContentPartType = "image"
)

var ModelContentPartTypes = []ModelContentPartType{ModelContentPartTypeText, ModelContentPartTypeImage}

func (v ModelContentPartType) Valid() bool {
	switch v {
	case ModelContentPartTypeText, ModelContentPartTypeImage:
		return true
	}
	return false
}

// ModelImageMimeType is the MIME type of an inline image part in ModelMessage.
type ModelImageMimeType string

// ModelContentPart is one structured content block of a ModelMessage.
type ModelContentPart struct {
	Type        ModelContentPartType `json:"type"`
	Text        string               `json:"text,omitempty"`
	MimeType    ModelImageMimeType   `json:"mime_type,omitempty"`
	ImageBase64 string               `json:"image_base64,omitempty"`
}

// ModelImageInputUnsupported is the error data for image_input_unsupported.
type ModelImageInputUnsupported struct {
	Model  string `json:"model"`
	Reason string `json:"reason,omitempty"`
}

// DeviceRelayDevicesParams: device.relay.devices (device.relay:<channel>).
type DeviceRelayDevicesParams struct {
	Channel string `json:"channel"`
}

// DeviceRelayDevice describes one online paired full-access device advertising a relay channel.
type DeviceRelayDevice struct {
	DeviceID        string          `json:"device_id"`
	CredentialID    string          `json:"credential_id,omitempty"`
	Name            string          `json:"name"`
	Platform        string          `json:"platform"`
	AppVersion      string          `json:"app_version,omitempty"`
	Online          bool            `json:"online"`
	Primary         bool            `json:"primary"`
	Channel         string          `json:"channel"`
	ProtocolVersion int             `json:"protocol_version"`
	Meta            json.RawMessage `json:"meta,omitempty"`
	ConnectedSince  time.Time       `json:"connected_since,omitzero"`
	LastSeen        time.Time       `json:"last_seen,omitzero"`
}

type DeviceRelayDevicesResult struct {
	Devices []DeviceRelayDevice `json:"devices"`
}

// DeviceRelayCallParams: device.relay.call (device.relay:<channel>).
type DeviceRelayCallParams struct {
	DeviceID  string          `json:"device_id"`
	Channel   string          `json:"channel"`
	CallID    string          `json:"call_id,omitempty"`
	TimeoutMs int             `json:"timeout_ms,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// DeviceRelayError is the structured device-side error returned inside DeviceRelayCallResult when ok is false.
type DeviceRelayError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type DeviceRelayCallResult struct {
	CallID   string            `json:"call_id"`
	DeviceID string            `json:"device_id"`
	Channel  string            `json:"channel"`
	Ok       bool              `json:"ok"`
	Result   json.RawMessage   `json:"result,omitempty"`
	Error    *DeviceRelayError `json:"error,omitempty"`
}

// DeviceRelayCancelParams: device.relay.cancel (device.relay:<channel>).
type DeviceRelayCancelParams struct {
	DeviceID string `json:"device_id"`
	Channel  string `json:"channel"`
	CallID   string `json:"call_id"`
	Reason   string `json:"reason,omitempty"`
}

type DeviceRelayCancelResult struct {
	Cancelled bool `json:"cancelled"`
}

func init() {
	newDef["ModelContentPart"] = func() any { return new(ModelContentPart) }
	newDef["ModelImageInputUnsupported"] = func() any { return new(ModelImageInputUnsupported) }
	newDef["DeviceRelayDevicesParams"] = func() any { return new(DeviceRelayDevicesParams) }
	newDef["DeviceRelayDevice"] = func() any { return new(DeviceRelayDevice) }
	newDef["DeviceRelayDevicesResult"] = func() any { return new(DeviceRelayDevicesResult) }
	newDef["DeviceRelayCallParams"] = func() any { return new(DeviceRelayCallParams) }
	newDef["DeviceRelayError"] = func() any { return new(DeviceRelayError) }
	newDef["DeviceRelayCallResult"] = func() any { return new(DeviceRelayCallResult) }
	newDef["DeviceRelayCancelParams"] = func() any { return new(DeviceRelayCancelParams) }
	newDef["DeviceRelayCancelResult"] = func() any { return new(DeviceRelayCancelResult) }
	Calls["device.relay.devices"] = Call{Name: "device.relay.devices", From: "program", Params: "DeviceRelayDevicesParams", Result: "DeviceRelayDevicesResult"}
	Calls["device.relay.call"] = Call{Name: "device.relay.call", From: "program", Params: "DeviceRelayCallParams", Result: "DeviceRelayCallResult"}
	Calls["device.relay.cancel"] = Call{Name: "device.relay.cancel", From: "program", Params: "DeviceRelayCancelParams", Result: "DeviceRelayCancelResult"}
}
