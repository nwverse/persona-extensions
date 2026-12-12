package vault

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"time"
)

var ErrExpired = errors.New("vault draft expired")

type Draft struct {
	DraftID         string    `json:"draft_id"`
	ExpectedVersion uint64    `json:"expected_version"`
	ExpiresAt       time.Time `json:"expires_at"`
	Action          string    `json:"action"`
}

type pendingDraft struct {
	Draft
	change []byte
}

func (service *Service) PrepareDraft(expectedVersion uint64, change Change) (Draft, error) {
	state, err := service.loadAt(expectedVersion)
	if err != nil {
		return Draft{}, err
	}
	now := service.now().UTC()
	action, err := state.apply(ActorAssistant, change, now)
	if err != nil {
		return Draft{}, err
	}
	frozen, err := json.Marshal(change)
	if err != nil {
		return Draft{}, ErrInvalid
	}
	draft := Draft{rand.Text(), expectedVersion, now.Add(15 * time.Minute), action}
	service.draftMu.Lock()
	defer service.draftMu.Unlock()
	maps.DeleteFunc(service.drafts, func(_ string, pending pendingDraft) bool { return !now.Before(pending.ExpiresAt) })
	service.drafts[draft.DraftID] = pendingDraft{draft, frozen}
	return draft, nil
}

func (service *Service) loadDraft(id string, expectedVersion uint64, consume bool) (*snapshot, pendingDraft, error) {
	state, err := service.loadAt(expectedVersion)
	if err != nil {
		return nil, pendingDraft{}, err
	}
	service.draftMu.Lock()
	defer service.draftMu.Unlock()
	pending, ok := service.drafts[id]
	if !ok {
		return nil, pendingDraft{}, ErrInvalid
	}
	if pending.ExpectedVersion != expectedVersion {
		return nil, pendingDraft{}, ErrConflict
	}
	if !service.now().Before(pending.ExpiresAt) {
		delete(service.drafts, id)
		return nil, pendingDraft{}, ErrExpired
	}
	if consume {
		delete(service.drafts, id)
	}
	return state, pending, nil
}

func (service *Service) ValidateDraft(id string, expectedVersion uint64) (Draft, error) {
	_, pending, err := service.loadDraft(id, expectedVersion, false)
	return pending.Draft, err
}

func (service *Service) CommitDraft(id string, expectedVersion uint64) (uint64, error) {
	state, pending, err := service.loadDraft(id, expectedVersion, true)
	if err != nil {
		return 0, err
	}
	var change Change
	if json.Unmarshal(pending.change, &change) != nil {
		return 0, ErrInvalid
	}
	action, err := state.apply(ActorAssistant, change, service.now().UTC())
	if err != nil {
		return 0, err
	}
	return service.commit(state, expectedVersion, ActorAssistant, action)
}
