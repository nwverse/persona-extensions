package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestReadOnlyProductionSourceHasNoWriteSurface(t *testing.T) {
	files := []string{"app.go", "client.go", "tools.go", "model.go", "main.go"}
	methodPattern := regexp.MustCompile(`http\.Method[A-Za-z]+`)
	forbidden := []string{
		"actions." + "list",
		"actions." + "describe",
		"actions." + "do",
		"runtime." + "hello",
		"session." + "start",
		"nav_" + "page",
		"memory_" + "sources",
		"info/" + "search",
		"go func(",
		"os.Open",
		"os.ReadFile",
		"database/sql",
		"filepath.",
		`Header.Set("Cookie"`,
		`Header.Set("Origin"`,
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, method := range methodPattern.FindAllString(source, -1) {
			if method != "http.MethodGet" {
				t.Fatalf("%s uses %s; only read-only GET is allowed", name, method)
			}
		}
		for _, needle := range forbidden {
			if strings.Contains(source, needle) {
				t.Fatalf("%s contains forbidden read/write surface %q", name, needle)
			}
		}
	}
}

func TestManifestRequestsNoKnowledgeOrMemoryPermissions(t *testing.T) {
	raw, err := os.ReadFile("persona-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, scope := range []string{
		"kb.read", "kb.write", "assistant.entries.read", "assistant.entries.write",
		"assistant.memory.read", "assistant.memory.write", "owner_trust",
	} {
		if strings.Contains(text, scope) {
			t.Fatalf("manifest requests forbidden scope or trust %q", scope)
		}
	}
	for _, key := range []string{
		`"write_policies"`, `"confirm_always"`, `"contributes": {"ui"`, `"memory_sources"`,
	} {
		if strings.Contains(text, key) {
			t.Fatalf("manifest contains forbidden key %s", key)
		}
	}
}

func TestFixturesUseSyntheticIdentifiersOnly(t *testing.T) {
	files := []string{"enkeep_info_test.go"}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, realWorldMarker := range []string{
			"enkeep_session=", "ejv_", "ghp_", "AKIA", "BEGIN PRIVATE KEY",
		} {
			if strings.Contains(text, realWorldMarker) {
				t.Fatalf("%s contains credential-shaped fixture marker %q", name, realWorldMarker)
			}
		}
	}
}
