module github.com/nwverse/persona-extensions/extensions/code-mode

go 1.27.1

require (
	github.com/dop251/goja v0.0.0-20261218234239-9cb56fad7b37
	github.com/nwverse/persona-extensions/pluginkit v0.0.0
	github.com/nwverse/persona/sdk/go v0.0.0
)

require (
	github.com/dlclark/regexp2/v2 v2.11.0 // indirect
	github.com/go-sourcemap/sourcemap v2.1.3+incompatible // indirect
	github.com/google/pprof v0.0.0-20230207041349-798e818bf904 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace github.com/nwverse/persona/sdk/go => ../../sdk/go

replace github.com/nwverse/persona-extensions/pluginkit => ../../pluginkit
