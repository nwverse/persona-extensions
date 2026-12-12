package main

import (
	"context"

	"github.com/nwverse/persona-extensions/extensions/steam/internal/guide"
	"github.com/nwverse/persona/sdk/go/wire"
)

func indexVisibleEntries(entries []guide.Entry) map[string]guide.Entry {
	out := make(map[string]guide.Entry, len(entries))
	for _, entry := range entries {
		out[entry.ID] = entry
	}
	return out
}

func guideEntryRow(_ guideUIText, entry guide.Entry, _ []string, _ guidePatchBadgeKind, keyPrefix string) wire.Component {
	return wire.Component{Type: wire.ComponentRow, Key: keyPrefix + entry.ID, Title: entry.Title}
}

func (a *app) guideWikiSections(_ *text, gt guideUIText, _ guideQueries, _ guide.Guide, _ pageState, _ map[string]guidePatchBadgeKind, _ bool) []wire.Section {
	return []wire.Section{{Key: "guide-wiki-stub", Title: gt.tabWiki, Items: []wire.Component{empty(gt.wikiEmpty)}}}
}

func (a *app) guideEntryDetailPage(_ context.Context, _ *steamData, t *text, gt guideUIText, _ guideQueries, _ guide.Guide, _ pageState) *wire.View {
	return &wire.View{Title: gt.tabWiki, Sections: []wire.Section{{Link: &wire.SectionLink{Title: t.back, Action: wire.Action{ID: "back"}}, Items: []wire.Component{empty(gt.guideNotFound)}}}}
}

func (a *app) guideBuildsAndTablesSections(gt guideUIText, _ guideQueries, _ uiReqMeta, _ map[string]guidePatchBadgeKind) []wire.Section {
	return []wire.Section{{Key: "guide-builds-stub", Title: gt.tabBuilds, Items: []wire.Component{empty(gt.buildsEmpty)}}}
}

func (a *app) guideBuildDetailPage(_ context.Context, _ *steamData, t *text, gt guideUIText, _ guideQueries, _ guide.Guide, _ pageState) *wire.View {
	return &wire.View{Title: gt.buildDetailTitle, Sections: []wire.Section{{Link: &wire.SectionLink{Title: t.back, Action: wire.Action{ID: "back"}}, Items: []wire.Component{empty(gt.guideNotFound)}}}}
}
