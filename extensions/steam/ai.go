package main

import (
	"log"
	"slices"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	libraryRecommendAction     = "library-recommend"
	libraryRecommendPromptID   = "steam-library-recommend"
	libraryRecommendPromptText = "今晚只从我的 Steam 游戏库中挑选已拥有的游戏。请用 steam_tonight_pick 获取候选，按需用 steam_library 和 steam_backlog_summary 核对游玩记录、评分和进度，推荐最多 3 款并说明理由。不要搜索商店或推荐购买。若无法读取游戏库，请告诉我并询问我有哪些游戏，不要猜测。"
)

type steamAI struct {
	active    map[string][]string
	discovery aiCapability
	guide     aiCapability
}

func initSteamAI(dir string, active map[string][]string, research bool) steamAI {
	connector := active == nil || slices.Contains(active["connectors"], extensionID)
	publish := func(skillDir, id string, content []byte, allowed bool) aiCapability {
		enabled := allowed && slices.Contains(active["skills"], id)
		err := syncSteamSkill(dir, skillDir, id, content, enabled)
		capability := aiCapability{ToolsEnabled: connector && allowed}
		switch {
		case err != nil:
			log.Printf("steam: could not update %s", id)
			capability.Skill = skillUnavailable
		case active == nil:
			capability.Skill = skillUnknown
		case !enabled:
			capability.Skill = skillOff
		case dir == "":
			capability.Skill = skillUnavailable
		default:
			capability.Skill = skillPublished
		}
		return capability
	}
	return steamAI{
		active:    active,
		discovery: publish(discoverySkillDir, discoverySkillID, discoverySkill, research),
		guide:     publish(guideSkillDir, guideSkillID, guideSkill, true),
	}
}

func (ai steamAI) setupHint(t *text, action string) string {
	var prompt string
	capability, off := ai.guide, t.ai.guideOff
	switch {
	case action == gameRecommendAction:
		prompt, capability, off = gameRecommendPromptID, ai.discovery, t.ai.discoveryOff
	case action == libraryRecommendAction:
		prompt = libraryRecommendPromptID
	case action == topicBuildSubmitAction || strings.HasPrefix(action, buildTopicPrefix):
		prompt = topicBuildPromptID
	case action == topicRefreshAction:
		prompt = topicRefreshPromptID
	case action == mahjongAskAIAction:
		prompt = mahjongReviewPromptID
	default:
		return ""
	}
	if ai.active != nil && !slices.Contains(ai.active["connectors"], extensionID) {
		return t.ai.connectorOff
	}
	if ai.active != nil && !slices.Contains(ai.active["prompts"], prompt) {
		return t.ai.promptOff
	}
	if action == libraryRecommendAction {
		return ""
	}
	if !capability.ToolsEnabled {
		return t.ai.toolsOff
	}
	switch capability.Skill {
	case skillOff:
		return off
	case skillUnavailable:
		return t.ai.publishFailed
	case skillUnknown:
		return t.ai.unknown
	}
	return ""
}

func (a *app) prepareView(t *text, view *wire.View) {
	if view == nil {
		return
	}
	a.images.applyArtwork(view)
	for index := range view.Sections {
		section := &view.Sections[index]
		for position := range section.Items {
			item := &section.Items[position]
			if item.Action == nil {
				continue
			}
			if hint := a.ai.setupHint(t, item.Action.ID); hint != "" {
				item.Type, item.Subtitle = wire.ComponentRow, hint
				item.Action = &wire.Action{ID: openSettingsAction}
				if section.Footer == t.topics.composeFooter {
					section.Footer = ""
				}
			}
		}
	}
}
