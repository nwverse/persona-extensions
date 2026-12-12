package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestAIEntryAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, discoveryHint, guideHint string
	}{
		{"default", "Research tools are on", "Guide skill is off"},
		{"guide only", "Research tools are on", ""},
		{"discovery only", "", "Guide skill is off"},
		{"unknown", "Skill status is unknown", "Skill status is unknown"},
		{"publish error", "Skill could not be published", ""},
		{"connector off", "Steam connector is off", "Steam connector is off"},
		{"prompt off", "Quick prompt is off", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PERSONA_EXTENSION_DATA_DIR", dir)
			if tc.name == "publish error" {
				requireStoreOK(t, os.MkdirAll(filepath.Join(dir, discoverySkillDir, discoverySkillID, "SKILL.md"), 0o700))
			}
			fake := newFakeSteam(t, time.Second)
			steam := &app{}
			host := exttest.StartWith(t, manifest, serveSteam(t, steam, fake.http, time.Now), func(params *wire.InitializeParams) {
				params.Config = json.RawMessage(fmt.Sprintf(`{"steam_id":%q}`, fixtureID))
				params.Secrets = map[string]string{keyName: fake.key}
				switch tc.name {
				case "default":
					delete(params.Active, "skills")
				case "guide only":
					params.Active["skills"] = []string{guideSkillID}
				case "discovery only":
					params.Active["skills"] = []string{discoverySkillID}
				case "unknown":
					params.Active = nil
				case "connector off":
					delete(params.Active, "connectors")
				case "prompt off":
					params.Active["prompts"] = slices.DeleteFunc(params.Active["prompts"], func(id string) bool { return id == gameRecommendPromptID })
				}
			})
			nav := dslNav(15, "en")
			overview := viewAnswer(t, host, nav)
			topics := act(t, host, nav, overview, tabAction, map[string]string{tabField: tabTopics})
			landing := act(t, host, nav, topics, openTopicPrefix+"646570", nil)
			check := func(view wire.View, key, action, hint string) {
				t.Helper()
				row := findComponentByKey(view, key)
				if row == nil || row.Action == nil {
					t.Fatalf("missing AI entry %q", key)
				}
				if hint == "" {
					if row.Action.ID != action {
						t.Fatalf("available action %q was blocked", key)
					}
					return
				}
				contains(t, row.Subtitle, hint)
				if row.Action.ID != openSettingsAction || row.Action.Submit {
					t.Fatalf("%q should go to settings without submitting: %+v", key, row.Action)
				}
				if result := actionResult(t, host, nav, view, action, nil); result.OpenURL != steamSettingsURL {
					t.Fatalf("stale action %q bypassed setup: %+v", action, result)
				}
			}
			check(overview, gameRecommendAction, gameRecommendAction, tc.discoveryHint)
			check(topics, "topic-build-submit", topicBuildSubmitAction, tc.guideHint)
			check(landing, buildTopicPrefix+"646570", buildTopicPrefix+"646570", tc.guideHint)
			if tc.name == "default" {
				localized := viewAnswer(t, host, dslNav(12, "zh-Hans"))
				check(localized, gameRecommendAction, gameRecommendAction, "调研工具已开启，游戏发现技能未开启")
				tonight := act(t, host, nav, overview, tonightAction, nil)
				check(tonight, libraryRecommendAction, libraryRecommendAction, "")
				result := actionResult(t, host, nav, tonight, libraryRecommendAction, nil)
				if result.OpenURL != topicComposeURL(libraryRecommendPromptID, libraryRecommendPromptText) {
					t.Fatalf("library-only picks should not need a skill: %+v", result)
				}
			}
			if active, err := steam.stores.topics.Context(); err != nil || active != nil {
				t.Fatalf("setup should not save a topic context: %+v, %v", active, err)
			}
		})
	}
}

func TestTonightNeedsVisibleOwnedGames(t *testing.T) {
	for _, body := range []string{`{"response":{}}`, `{"response":{"game_count":0,"games":[]}}`} {
		fake := newFakeSteam(t, time.Second)
		fake.reply(ownedPath, 200, body)
		host := startTestHost(t, fake, fixtureID, "US", t.TempDir())
		nav := dslNav(14, "en")
		tonight := act(t, host, nav, viewAnswer(t, host, nav), tonightAction, nil)
		if findComponentByKey(tonight, libraryRecommendAction) != nil || findComponentByKey(tonight, gameRecommendAction) != nil {
			t.Fatalf("offered AI picks without a visible library: %s", body)
		}
	}
}
