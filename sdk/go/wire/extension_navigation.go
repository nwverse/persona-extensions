package wire

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only full extension pages negotiate these links. Do not add them to
// checkEntityOpen, which also controls Agent and Dashboard pages.
func extensionPagePath(target string) (string, bool) {
	if path, ok := strings.CutPrefix(target, "persona://open/"); ok {
		return path, true
	}
	path, ok := strings.CutPrefix(target, "persona://")
	return path, ok && strings.HasPrefix(path, "kb/")
}

func checkExtensionPagePath(path string) error {
	invalid := errors.New("open: invalid conversation or knowledge entry")
	if strings.ContainsAny(path, "?#") {
		return invalid
	}
	route, rest, ok := strings.Cut(path, "/")
	if !ok {
		return invalid
	}
	switch route {
	case "kb":
		kind, id, ok := strings.Cut(rest, "/")
		if !ok || !slices.Contains(KBKinds, kind) {
			return invalid
		}
		rest = id
	case "persona":
	default:
		return invalid
	}
	id, err := url.PathUnescape(rest)
	if err != nil || !utf8.ValidString(id) || strings.Contains(id, "\\") || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return invalid
	}
	if route == "persona" && (id == "new" || strings.Contains(id, "/")) {
		return invalid
	}
	for part := range strings.SplitSeq(id, "/") {
		if part == "" || part == "." || part == ".." {
			return invalid
		}
	}
	return nil
}

// RequiresPageNavigation19 identifies actions that need the UI 19 page navigator.
func RequiresPageNavigation19(a *Action) bool {
	if a == nil {
		return false
	}
	_, page := extensionPagePath(a.Open)
	return page
}

// StripPageLinksBefore19 removes unsupported actions throughout a view, including nested controls.
func StripPageLinksBefore19(v *View) {
	filterViewActions(v, RequiresPageNavigation19, nil)
}
