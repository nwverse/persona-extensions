module github.com/nwverse/persona-extensions/extensions/voice

go 1.27.1

require (
	github.com/coder/websocket v1.8.15
	github.com/nwverse/persona-extensions/pluginkit v0.0.0
	github.com/nwverse/persona/sdk/go v0.0.0
	golang.org/x/text v0.42.0
)

replace github.com/nwverse/persona-extensions/pluginkit => ../../pluginkit

replace github.com/nwverse/persona/sdk/go => ../../sdk/go
