package hubconn

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/imessagewire"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Conn is the hub-side imessage connector: one picked Mac (machine, the hub machine id), its display name from the
// machines API (name), and the nodes.call caller that reaches the Mac's reader. It is the package's port of the
// built-in module's Remote (server/internal/modules/imessage/remote.go at the pinned parity commit), with the
// connector-protocol handler added. All status state is guarded by mu; the check loop is the only writer besides
// Check calls from the status route.
type Conn struct {
	// machine is the picked Mac's hub id (config.machines[0]); "" means no Mac is picked.
	machine string
	// name returns the Mac's display name for the Chinese status words; the production closure reads the
	// MachineNamer cache and falls back to the id.
	name func() string
	// nodes reaches the Mac's imessage program through the hub's nodes.call.
	nodes NodeCaller
	// now is the injectable clock for the LastSync stamp (tests fix it).
	now func() time.Time
	// zone is the user's time zone from initialize's hub.timezone (UTC when absent or unknown); E3/E4 use it for
	// the times the models read.
	zone *time.Location

	// resolveName refreshes the machines-API name cache before each check; nil in unit tests that fix name.
	resolveName func(ctx context.Context, machine string) string

	mu     sync.Mutex
	status Status
	guide  []string
	via    string
	poke   chan struct{}
}

// Config constructs a Conn.
type Config struct {
	Machine     string
	Name        func() string
	Nodes       NodeCaller
	Now         func() time.Time
	Zone        *time.Location
	ResolveName func(ctx context.Context, machine string) string
}

// New builds a Conn with the injected dependencies and the built-in's initial "asking" status.
func New(cfg Config) *Conn {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	name := cfg.Name
	if name == nil {
		name = func() string { return cfg.Machine }
	}
	zone := cfg.Zone
	if zone == nil {
		zone = time.UTC
	}
	c := &Conn{
		machine:     cfg.Machine,
		name:        name,
		nodes:       cfg.Nodes,
		now:         now,
		zone:        zone,
		resolveName: cfg.ResolveName,
		poke:        make(chan struct{}, 1),
	}
	if cfg.Machine == "" {
		// No Mac is picked: install the setup state synchronously. hub.go starts Run (whose first Check sets the
		// same value) asynchronously, so a connector.status arriving immediately after initialize must not observe
		// the neutral "asking" error state first.
		c.status = Status{State: StateNotConfigured, Error: noMacText}
	} else {
		// The built-in NewRemote starts in the same neutral "asking" state; the first Check (Run calls it at once)
		// replaces it with the Mac's real status.
		c.status = Status{State: StateError, Error: "正在问 " + c.name() + "…"}
	}
	return c
}

// Machine is the picked Mac's id, as configured.
func (c *Conn) Machine() string { return c.machine }

// Zone returns the time zone the hub sent in initialize (UTC default).
func (c *Conn) Zone() *time.Location { return c.zone }

// Refresh asks the check loop to run again soon (a Mac connected, or a permission may have been granted). The
// signal is coalesced: at most one pending poke.
func (c *Conn) Refresh() {
	select {
	case c.poke <- struct{}{}:
	default:
	}
}

// MachineOnline is the connector.machines.online call: the picked Mac just connected, so look again. It mirrors
// Remote.MachineOnline, which compared the event's machine id with the configured id.
func (c *Conn) MachineOnline(id string) {
	if id == c.machine {
		c.Refresh()
	}
}

// Handle is the ext.Program "connector" namespace handler: method is without the "connector." prefix the SDK strips.
// E2 implements status and machines.online; the content and catalog/tool methods are E3/E4 and answer unknown_method.
func (c *Conn) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	// A connector program with one contribution routes only its own id, as ext.Methods.For("imessage") does; the
	// conformance harness and the hub both call status with the contribution named.
	if contribution := ext.Contribution(params); contribution != "" && contribution != imessagewire.ID {
		return nil, ext.NoContribution(contribution)
	}
	switch method {
	case "status":
		return c.Status(ctx), nil
	case "machines.online":
		var p wire.ConnectorMachineParams
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &ext.Error{Code: "invalid_params", Message: "machines.online: " + err.Error()}
			}
		}
		c.MachineOnline(p.Machine)
		return ext.Empty{}, nil
	default:
		return nil, ext.UnknownMethod("connector." + method)
	}
}
