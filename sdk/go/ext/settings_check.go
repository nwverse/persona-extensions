package ext

import (
	"net/http"

	"github.com/nwverse/persona/sdk/go/wire"
)

// SettingsCheckClient is the HTTP client a settings.check reaches the settings it checks with (#8459). With
// params.Proxy, it goes through the hub's proxy for this check only, which lets it reach the addresses the proposed
// settings name before they are saved. Without one (an older hub, or a program the proxy does not hold) it is an
// ordinary client, through the proxy of the program's environment. When params.Proxy is non-empty but invalid, every
// request fails closed with ErrInvalidProxy instead of falling back to a direct connection. Every returned client
// disables automatic redirects and enforces DefaultHTTPTimeout. Use it only while the check runs: the hub revokes the
// check's proxy once the check answers.
func SettingsCheckClient(params wire.SettingsCheckParams) *http.Client {
	if params.Proxy == "" {
		return NewSafeHTTPClient(DefaultHTTPTimeout)
	}
	u, err := parseProxyURL(params.Proxy)
	if err != nil {
		return NewSafeHTTPClient(DefaultHTTPTimeout, WithTransport(refusingRoundTripper{err: err}))
	}
	t := cloneDefaultTransport()
	t.Proxy = http.ProxyURL(u)
	t.DisableKeepAlives = true // the credential ends with the check: no connection is kept for later
	return NewSafeHTTPClient(DefaultHTTPTimeout, WithTransport(t))
}
