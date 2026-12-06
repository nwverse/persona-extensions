package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	maxPrompt = 100000
	maxURL    = 2048
)

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	modelPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	refPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/@+-]{0,255}$`)
	cursorPattern = regexp.MustCompile(`^[A-Za-z0-9._~:/+=-]{1,512}$`)
)

// decode reads tool arguments strictly: unknown fields and trailing values are errors.
func decode(raw json.RawMessage, out any) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid arguments: %s", clipText(err.Error(), 200))
	}
	if dec.More() {
		return errors.New("invalid arguments: trailing JSON value")
	}
	return nil
}

func validID(id string) error {
	if !idPattern.MatchString(id) {
		return errors.New("invalid Cursor agent id (expected something like bc-00000000-0000-0000-0000-000000000001)")
	}
	return nil
}

func validModel(model string) error {
	if !modelPattern.MatchString(model) {
		return errors.New("invalid model id; use one from cursor_cloud_models or \"default\"")
	}
	return nil
}

// validRef accepts a branch name or commit SHA usable as a git ref.
func validRef(ref, what string) error {
	if !refPattern.MatchString(ref) || strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".lock") {
		return fmt.Errorf("invalid %s", what)
	}
	return nil
}

// validHTTPS checks a public https URL without credentials, query or fragment.
func validHTTPS(raw, what string) (*url.URL, error) {
	if raw == "" || len(raw) > maxURL || strings.ContainsAny(raw, " \t\r\n\x00") {
		return nil, fmt.Errorf("invalid %s", what)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s must be an https URL without credentials", what)
	}
	return u, nil
}

func validRepository(raw string) error {
	u, err := validHTTPS(raw, "repository URL")
	if err != nil {
		return err
	}
	if parts := strings.Split(strings.Trim(u.Path, "/"), "/"); len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return errors.New("repository must look like https://github.com/<owner>/<repo>")
	}
	return nil
}

func validPRURL(raw string) error {
	u, err := validHTTPS(raw, "pull request URL")
	if err != nil {
		return err
	}
	if !strings.Contains(u.Path, "/pull/") {
		return errors.New("pull request URL must look like https://github.com/<owner>/<repo>/pull/<number>")
	}
	return nil
}

func validPrompt(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("prompt is required")
	}
	if len([]rune(text)) > maxPrompt {
		return fmt.Errorf("prompt is longer than %d characters", maxPrompt)
	}
	for _, r := range text {
		if r == 0 || (r < 32 && r != '\n' && r != '\t' && r != '\r') {
			return errors.New("prompt contains control characters")
		}
	}
	return nil
}

func validArtifactPath(path string) error {
	if !strings.HasPrefix(path, "/") || len(path) > 1024 || strings.Contains(path, "..") || strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("artifact path must be an absolutePath from cursor_cloud_artifacts")
	}
	return nil
}

func validCursor(cursor string) error {
	if cursor != "" && !cursorPattern.MatchString(cursor) {
		return errors.New("invalid page cursor")
	}
	return nil
}

// safeLink returns raw when it is an https link the apps may open, else "".
func safeLink(raw string) string {
	if raw == "" || len(raw) > maxURL || strings.ContainsAny(raw, " \t\r\n\x00") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return raw
}
