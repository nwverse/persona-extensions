package vault

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"time"
)

var (
	ErrExpired   = errors.New("vault draft expired")
	ErrReplay    = errors.New("vault request already attempted")
	ErrUncertain = errors.New("vault save outcome uncertain")
	credential   = regexp.MustCompile(`(?i)(^|[^a-z])(cvv|cvc|otp|pin|password|passcode|door[ _-]?code|wi[ -]?fi[ _-]?(password|key|密码|密钥))([^a-z]|$)|验证码|动态码|门禁|门锁码|密码|口令|安全码`)
)

type Draft struct {
	DraftID         string    `json:"draft_id"`
	ExpectedVersion uint64    `json:"expected_version"`
	ExpiresAt       time.Time `json:"expires_at"`
	Action          string    `json:"action"`
	RecordID        string    `json:"record_id"`
	TemplateID      string    `json:"template_id"`
	Preview         string    `json:"preview"`
	NewSubject      bool      `json:"new_subject,omitempty"`
}

type pendingDraft struct {
	Draft
	record Record
}

func (service *Service) PrepareDraft(input Record) (Draft, error) {
	state, version, err := service.load()
	if err != nil {
		return Draft{}, err
	}
	if input.Sensitivity != Inherit || input.FieldSensitivity != nil || credential.MatchString(input.Title) {
		return Draft{}, ErrForbidden
	}
	draft := Draft{DraftID: rand.Text(), ExpectedVersion: version}
	var record Record
	if input.ID == "" {
		draft.Action = "create_record"
		record = Record{ID: "rec_" + rand.Text(), SubjectID: "subj_self", Title: input.Title, TemplateID: input.TemplateID, Fields: map[string]string{}}
		draft.NewSubject = state.Subjects[record.SubjectID].ID == ""
	} else {
		draft.Action = "update_record"
		record = state.Records[input.ID]
		if record.ID == "" || input.Title != "" || input.TemplateID != "" {
			return Draft{}, ErrInvalid
		}
		record.Fields = maps.Clone(record.Fields)
	}
	input.TemplateID = record.TemplateID
	fields, err := input.fields()
	if err != nil {
		return Draft{}, err
	}
	var preview []string
	for _, item := range fields {
		key := item.spec.Key
		level := record.effective(item.spec)
		if credential.MatchString(item.value) || item.level == L3 || level == L3 || (record.Fields[key] == "" && level != item.level) {
			return Draft{}, ErrForbidden
		}
		record.Fields[key] = item.value
		preview = append(preview, fmt.Sprintf("%s (%s, L%d): %s", item.spec.Label, key, level, item.masked()))
	}
	draft.RecordID, draft.TemplateID = record.ID, record.TemplateID
	draft.Preview = strings.Join(preview, "; ")
	record.Sensitivity, record.FieldSensitivity = Inherit, nil
	now := service.now().UTC()
	draft.ExpiresAt = now.Add(15 * time.Minute)
	pending := pendingDraft{Draft: draft, record: record}
	if _, err := state.applyDraft(pending, now); err != nil {
		return Draft{}, err
	}
	service.draftMu.Lock()
	defer service.draftMu.Unlock()
	maps.DeleteFunc(service.drafts, func(_ string, pending pendingDraft) bool { return !now.Before(pending.ExpiresAt) })
	service.drafts[draft.DraftID] = pending
	return draft, nil
}

func (state *snapshot) applyDraft(draft pendingDraft, now time.Time) (string, error) {
	if draft.NewSubject {
		id := draft.record.SubjectID
		state.Subjects[id] = Subject{ID: id, Kind: Person, Title: "本人"}
	}
	return state.apply(ActorAssistant, Change{Record: &draft.record}, now)
}

func (service *Service) loadDraft(id string, expectedVersion uint64) (*snapshot, pendingDraft, error) {
	state, err := service.loadAt(expectedVersion)
	if err != nil {
		return nil, pendingDraft{}, err
	}
	pending, ok := service.drafts[id]
	if !ok {
		return nil, pendingDraft{}, ErrInvalid
	}
	if pending.ExpectedVersion != expectedVersion {
		return nil, pendingDraft{}, ErrConflict
	}
	if !service.now().Before(pending.ExpiresAt) {
		return nil, pendingDraft{}, ErrExpired
	}
	return state, pending, nil
}

func (service *Service) ValidateDraft(id string, expectedVersion uint64) (Draft, error) {
	service.draftMu.Lock()
	defer service.draftMu.Unlock()
	_, pending, err := service.loadDraft(id, expectedVersion)
	return pending.Draft, err
}

type Receipt struct {
	RecordID string
	Version  uint64
}

func (service *Service) CommitDraft(id string, expectedVersion uint64, requestID string) (Receipt, error) {
	if strings.TrimSpace(requestID) == "" {
		return Receipt{}, ErrInvalid
	}
	service.draftMu.Lock()
	defer service.draftMu.Unlock()
	state, pending, err := service.loadDraft(id, expectedVersion)
	if err != nil {
		return Receipt{}, err
	}
	if state.AppliedRequests[requestID] || service.uncertain[requestID] {
		return Receipt{}, ErrReplay
	}
	delete(service.drafts, id)
	action, err := state.applyDraft(pending, service.now().UTC())
	if err != nil {
		return Receipt{}, err
	}
	if state.AppliedRequests == nil {
		state.AppliedRequests = make(map[string]bool)
	}
	state.AppliedRequests[requestID] = true
	version, err := service.commit(state, expectedVersion, ActorAssistant, action)
	if err != nil {
		if service.uncertain == nil {
			service.uncertain = make(map[string]bool)
		}
		service.uncertain[requestID] = true
		return Receipt{}, errors.Join(ErrUncertain, err)
	}
	return Receipt{RecordID: pending.RecordID, Version: version}, nil
}
