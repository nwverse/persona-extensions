package main

import (
	"context"

	"github.com/nwverse/persona-extensions/extensions/steam/internal/guide"
	"github.com/nwverse/persona-extensions/extensions/steam/internal/workspace"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type guidePatchBadgeKind int

const (
	guidePatchBadgeNone guidePatchBadgeKind = iota
	guidePatchBadgePending
	guidePatchBadgeVerified
	guidePatchBadgeRevised
)

func visiblePersonalNotes(notes []guide.PersonalNote, _ guide.View) []guide.PersonalNote {
	return notes
}
func notesForEntry(_ []guide.PersonalNote, _ string) []guide.PersonalNote               { return nil }
func guideEntryPatchStates(_ guideQueries, _ guide.View) map[string]guidePatchBadgeKind { return nil }
func guideItemPatchBadge(_ guideUIText, _ guidePatchBadgeKind, _ string) *wire.Badge    { return nil }
func guideHeaderPatchBadge(_ guideUIText, _ guidePatchStatus, _ bool) *wire.Badge       { return nil }
func guideSourceComponents(_ guideUIText, _ guide.Source, _ string) []wire.Component    { return nil }

func (a *app) guideMineSections(gt guideUIText, _ guide.View, _ guide.Guide, _ pageState, _, _ int, _ bool) []wire.Section {
	return []wire.Section{{Key: "guide-mine-stub", Title: gt.tabMine, Items: []wire.Component{empty(gt.notesEmpty)}}}
}

func (a *app) guideEntryNotesSection(gt guideUIText, _ guide.Entry, _ []guide.PersonalNote, _ pageState) wire.Section {
	return wire.Section{Key: "guide-entry-notes-stub", Title: gt.notesSectionTitle, Items: []wire.Component{empty(gt.notesEmpty)}}
}

func (a *app) guideUpdatesAndSourcesSections(gt guideUIText, _ guideQueries, _ guide.Guide, _ guidePatchStatus, _ bool, _ map[string]guidePatchBadgeKind) []wire.Section {
	return []wire.Section{{Key: "guide-updates-stub", Title: gt.tabUpdates, Items: []wire.Component{empty(gt.patchNoNews)}}}
}

func (a *app) readGuideForEdit(scope workspace.Scope, appID uint32) (workspace.ObjectRef, guide.Guide, error) {
	ref, err := guideRef(scope, appID)
	if err != nil {
		return workspace.ObjectRef{}, guide.Guide{}, err
	}
	book, _, err := a.guideStore().Read(scope, ref)
	return ref, book, err
}

func (a *app) commitGuidePlayerEdit(scope workspace.Scope, ref workspace.ObjectRef, change guide.PlayerEdit) error {
	_, ver, err := a.guideStore().Read(scope, ref)
	if err != nil {
		return err
	}
	_, _, err = a.guideStore().EditPlayer(scope, ref, workspace.Edit[guide.PlayerEdit]{ExpectedRevision: ver, RequestID: guideRequestID("player"), Operation: change})
	return err
}

func (a *app) handleGuideStageAdvance(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideStageSelect(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState, _ string) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideSpoilerSave(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideFavoriteToggle(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState, _ string) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideNoteSave(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuidePatchTrack(_ context.Context, t *text, _ guideUIText, _ workspace.Scope, _ *pageState) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideReviewEntry(_ context.Context, _ *ext.UIRequest, t *text, _ guideUIText, _ workspace.Scope, _ *pageState, _ string) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
func (a *app) handleGuideReviewAll(_ context.Context, t *text, _ guideUIText, _ workspace.Scope, _ *pageState) (*wire.ActionResult, bool, error) {
	return nil, true, invalid(t.invalidAction)
}
