package curate

// The daily pass's own checkpoint: a small per-day directory next to the state, never the state itself.
//
//	<dataDir>/checkpoints/daily-YYYY-MM-DD/
//	  meta.json                 atomic: stage, completed stages, unit counts, graceful stop, commit in progress
//	  stage1-triage.json        atomic: the triage replies, the digest request inputs, the stance units
//	  stage2-delta.jsonl        append+fsync: one line per digested unit (the answers stay in raw/)
//	  stage3-consolidate.jsonl  append+fsync: the consolidation replies
//	  stage4a-gather.json       atomic: what the signals gather read
//	  stage4a-signals.jsonl     append+fsync: the correction, issue and dig replies
//	  stage4c-export.jsonl      append+fsync: the exit rewrite and emptiness replies
//	  stage6-stance.jsonl       append+fsync: the stance replies and the pass summary
//
// Until Stage 5 commits, a daily pass writes nothing to state.json: everything it changes stays in memory, and
// every model reply it receives is appended to the running stage's file before it is used. A pass stopped at any
// point (a shutdown, a crash) therefore restarts from the state it started from, builds the same requests, and is
// answered from the checkpoint without calling the model again: the already finished stages and batches cost no
// call, and what they write is written once, by the one commit. Replies are matched by a hash of the request and
// the number of times the pass made that same request, so a retry after an unreadable answer still sees the reply
// it saw the first time. The directory is removed once Stage 6 completes; directories older than a week go then.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

const (
	// DailyCheckpointRoot is the directory under the data directory that holds the per-day checkpoints.
	DailyCheckpointRoot = "checkpoints"
	// DailyCheckpointVersion is the on-disk format of meta.json and the stage files.
	DailyCheckpointVersion = 1
	// dailyCheckpointKeepDays bounds how long an abandoned day's checkpoint is kept.
	dailyCheckpointKeepDays = 7
	// dailyDrainBudget is what a running pass needs to stop at a cancel: the in-flight call is abandoned, the
	// workers exit and the last records are already on disk, so only meta.json is written.
	dailyDrainBudget = 1500 * time.Millisecond
	// dailyMetaThrottle bounds how often unit progress rewrites meta.json between stage changes.
	dailyMetaThrottle = 5 * time.Second
)

// The daily stages a checkpoint records.
const (
	DailyStageS1 = "S1_read_triage"
	DailyStageS2 = "S2_digest"
	DailyStageS3 = "S3_consolidate"
	// DailyStageS3b marks settle_v2 done; it makes no model call.
	DailyStageS3b = "S3b_settle_v2"
	DailyStageS4a = "S4a_signals"
	DailyStageS4c = "S4c_exports"
	DailyStageS5  = "S5_commit"
	DailyStageS6  = "S6_stance"
)

// DailyStages lists the stages in execution order.
var DailyStages = []string{DailyStageS1, DailyStageS2, DailyStageS3, DailyStageS3b, DailyStageS4a, DailyStageS4c, DailyStageS5, DailyStageS6}

const (
	dailyMetaFile       = "meta.json"
	dailyStage1File     = "stage1-triage.json"
	dailyStage2File     = "stage2-delta.jsonl"
	dailyStage3File     = "stage3-consolidate.jsonl"
	dailyStage4aGather  = "stage4a-gather.json"
	dailyStage4aFile    = "stage4a-signals.jsonl"
	dailyStage4cFile    = "stage4c-export.jsonl"
	dailyStage6File     = "stage6-stance.jsonl"
	dailyStage4aSide    = "stage4a-signals-side.json"
	dailyCheckpointPref = "daily-"
)

// dailyStageFiles maps a recording stage to the append-only file its replies go to. Stage 1 keeps its replies in
// stage1-triage.json, written at the end of the stage and on a graceful stop.
var dailyStageFiles = map[string]string{
	DailyStageS2:  dailyStage2File,
	DailyStageS3:  dailyStage3File,
	DailyStageS3b: dailyStage3File,
	DailyStageS4a: dailyStage4aFile,
	DailyStageS4c: dailyStage4cFile,
	DailyStageS6:  dailyStage6File,
}

// DailyCheckpointMeta is meta.json.
type DailyCheckpointMeta struct {
	Version         int            `json:"version"`
	Day             string         `json:"day"`
	RunID           string         `json:"run_id,omitempty"`
	PromptVer       string         `json:"prompt_ver"`
	Ruleset         string         `json:"ruleset"`
	Forced          bool           `json:"forced,omitempty"`
	Stage           string         `json:"stage,omitempty"`
	CompletedStages []string       `json:"completed_stages,omitempty"`
	Done            int            `json:"done"`
	Total           int            `json:"total"`
	Counts          map[string]int `json:"counts,omitempty"`
	ActiveDayMarked bool           `json:"active_day_marked,omitempty"`
	// Running is true while a process is inside the pass; a graceful stop or the end of the pass clears it.
	Running bool `json:"running"`
	// Committing is true only while Stage 5 writes state.json: the one window a cutover should wait for.
	Committing   bool   `json:"committing,omitempty"`
	GracefulStop bool   `json:"graceful_stop,omitempty"`
	StopReason   string `json:"stop_reason,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	Resumes      int    `json:"resumes,omitempty"`
	Replayed     int    `json:"replayed,omitempty"`
	Recorded     int    `json:"recorded,omitempty"`
	Started      string `json:"started,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	// SideBaseline is the hash of the signals side ledger before the day's first Stage 4a ("absent": there was
	// none), SideAfter its hash after the latest attempt's signals run (prepareSignalsSide).
	SideBaseline string `json:"side_baseline,omitempty"`
	SideAfter    string `json:"side_after,omitempty"`
}

// HasCompleted reports whether stage is recorded as completed.
func (m *DailyCheckpointMeta) HasCompleted(stage string) bool {
	return m != nil && slices.Contains(m.CompletedStages, stage)
}

// dailyCkptRecord is one line of a stage file.
type dailyCkptRecord struct {
	Seq   int64          `json:"seq"`
	Kind  string         `json:"kind"` // reply | unit | pass
	Key   string         `json:"key,omitempty"`
	Step  string         `json:"step,omitempty"`
	Text  string         `json:"text,omitempty"`
	Model string         `json:"model,omitempty"`
	Unit  string         `json:"unit,omitempty"`
	Done  []string       `json:"done,omitempty"`
	Stats map[string]int `json:"stats,omitempty"`
	At    string         `json:"at,omitempty"`
}

// dailyStage1 is stage1-triage.json.
type dailyStage1 struct {
	Version  int    `json:"version"`
	Day      string `json:"day"`
	Complete bool   `json:"complete"`
	Units    int    `json:"units"`
	Admitted int    `json:"admitted"`
	Refused  int    `json:"refused_skipped,omitempty"`
	// StageLedger and RecordingLexicon are the digest requests' inputs taken from the state before Stage 2, kept so a
	// resumed pass builds byte-identical requests even if the state was written in between.
	StageLedger      *string `json:"stage_ledger,omitempty"`
	RecordingLexicon *string `json:"recording_lexicon,omitempty"`
	// StanceUnits is the capped stance slice taken after Stage 2, so Stage 6 can resume after the commit.
	StanceUnits    []stance.Unit     `json:"stance_units,omitempty"`
	StanceUnitsSet bool              `json:"stance_units_set,omitempty"`
	Replies        []dailyCkptRecord `json:"replies,omitempty"`
	At             string            `json:"at,omitempty"`
}

// dailyGather is stage4a-gather.json: what the signals gather read, for the status probe and the resume log.
type dailyGather struct {
	Version      int    `json:"version"`
	Day          string `json:"day"`
	Completed    bool   `json:"completed"`
	FoldBytes    int    `json:"fold_bytes"`
	SegmentBytes int    `json:"segment_bytes,omitempty"`
	UserMsgs     int    `json:"user_msgs"`
	Missing      int    `json:"missing,omitempty"`
	At           string `json:"at,omitempty"`
}

type dailyReply struct {
	text, model string
}

// dailyCheckpoint is one day's open checkpoint. Its methods are safe for concurrent use (prefetch workers record
// replies while the pass goes on).
type dailyCheckpoint struct {
	dir  string
	day  string
	now  func() time.Time
	logf func(string, ...any)

	mu        sync.Mutex
	meta      DailyCheckpointMeta
	stage     string
	replies   map[string]dailyReply
	occ       map[string]int
	seq       int64
	s1        dailyStage1
	s1Pending []dailyCkptRecord
	lastMeta  time.Time
	resumed   bool
	failed    error // the first write error; the pass goes on without the checkpoint
	closed    bool  // finished or discarded: nothing is written any more
}

// DailyCheckpointDir is the directory of day's checkpoint under dataDir.
func DailyCheckpointDir(dataDir, day string) string {
	return filepath.Join(dataDir, DailyCheckpointRoot, dailyCheckpointPref+day)
}

// openDailyCheckpoint opens day's checkpoint, resuming one left by an earlier pass with the same prompt, ruleset and
// force flag, or starting a new one (a stale or unreadable directory is removed first). A directory that cannot be
// created returns an error; the caller then runs without a checkpoint, as before.
func openDailyCheckpoint(dataDir, day string, forced bool, now func() time.Time, logf func(string, ...any)) (*dailyCheckpoint, error) {
	if dataDir == "" || day == "" {
		return nil, errors.New("daily checkpoint: no data directory")
	}
	if now == nil {
		now = time.Now
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	cp := &dailyCheckpoint{dir: DailyCheckpointDir(dataDir, day), day: day, now: now, logf: logf,
		replies: map[string]dailyReply{}, occ: map[string]int{}}
	meta, err := readDailyMeta(cp.dir)
	switch {
	case err == nil && meta.Version == DailyCheckpointVersion && meta.Day == day && meta.PromptVer == schema.DailyPrompt &&
		meta.Ruleset == schema.Ruleset && meta.Forced == forced:
		cp.meta = *meta
		cp.resumed = true
		if err := cp.load(); err != nil {
			logf("daily %s checkpoint unreadable, starting over: %v", day, err)
			if rerr := os.RemoveAll(cp.dir); rerr != nil {
				return nil, rerr
			}
			cp.reset(forced)
		}
	case err == nil || !errors.Is(err, os.ErrNotExist):
		// Another prompt, ruleset, force flag or an unreadable meta.json: what is there answers other requests.
		if err != nil {
			logf("daily %s checkpoint meta unreadable, starting over: %v", day, err)
		} else {
			logf("daily %s checkpoint from %s/%s (forced=%t) does not match the current run, starting over", day, meta.PromptVer, meta.Ruleset, meta.Forced)
		}
		if rerr := os.RemoveAll(cp.dir); rerr != nil {
			return nil, rerr
		}
		cp.reset(forced)
	default:
		cp.reset(forced)
	}
	if err := os.MkdirAll(cp.dir, 0o700); err != nil {
		return nil, err
	}
	if cp.resumed {
		cp.meta.Resumes++
		cp.meta.GracefulStop = false
		cp.meta.StopReason = ""
		logf("daily %s resumes from its checkpoint: completed=%v replies=%d units=%d", day, cp.meta.CompletedStages, len(cp.replies), cp.meta.Done)
	}
	cp.meta.Running = true
	cp.meta.Committing = false
	cp.mu.Lock()
	err = cp.writeMetaLocked()
	cp.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return cp, nil
}

func (cp *dailyCheckpoint) reset(forced bool) {
	cp.meta = DailyCheckpointMeta{Version: DailyCheckpointVersion, Day: cp.day, PromptVer: schema.DailyPrompt,
		Ruleset: schema.Ruleset, Forced: forced, Started: cp.now().UTC().Format(time.RFC3339)}
	cp.resumed = false
	cp.replies = map[string]dailyReply{}
	cp.s1 = dailyStage1{}
	cp.s1Pending = nil
	cp.seq = 0
}

// load reads the stage files of a resumed checkpoint, repairing a torn last line of each.
func (cp *dailyCheckpoint) load() error {
	if b, err := os.ReadFile(filepath.Join(cp.dir, dailyStage1File)); err == nil {
		var s1 dailyStage1
		if err := json.Unmarshal(b, &s1); err != nil {
			return fmt.Errorf("%s: %w", dailyStage1File, err)
		}
		if s1.Day == cp.day {
			cp.s1 = s1
			for _, r := range s1.Replies {
				cp.addReplyLocked(r)
			}
			cp.s1Pending = slices.Clone(s1.Replies)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	files := []string{dailyStage2File, dailyStage3File, dailyStage4aFile, dailyStage4cFile, dailyStage6File}
	for _, f := range files {
		n, repaired, err := readDailyJSONL(filepath.Join(cp.dir, f), func(r dailyCkptRecord) {
			if r.Seq > cp.seq {
				cp.seq = r.Seq
			}
			cp.addReplyLocked(r)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if repaired {
			cp.logf("daily %s checkpoint %s: torn last line cut, %d complete record(s) kept", cp.day, f, n)
		}
	}
	return nil
}

func (cp *dailyCheckpoint) addReplyLocked(r dailyCkptRecord) {
	if r.Kind == "reply" && r.Key != "" {
		cp.replies[r.Key] = dailyReply{text: r.Text, model: r.Model}
	}
}

func readDailyMeta(dir string) (*DailyCheckpointMeta, error) {
	b, err := os.ReadFile(filepath.Join(dir, dailyMetaFile))
	if err != nil {
		return nil, err
	}
	var m DailyCheckpointMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// readDailyJSONL reads a stage file record by record. A last line that is cut short or is not valid JSON (an append
// a crash interrupted) is cut off the file at the end of the last complete record, which every reader keeps. It
// returns the number of complete records and whether the file was repaired.
func readDailyJSONL(path string, fn func(dailyCkptRecord)) (int, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, nil
		}
		return 0, false, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var good int64
	n := 0
	torn := false
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			complete := line[len(line)-1] == '\n'
			var r dailyCkptRecord
			if !complete || json.Unmarshal(bytes.TrimSpace(line), &r) != nil {
				torn = true
				break
			}
			fn(r)
			n++
			good += int64(len(line))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return n, false, rerr
		}
	}
	if !torn {
		return n, false, nil
	}
	if err := f.Truncate(good); err != nil {
		return n, false, err
	}
	if err := f.Sync(); err != nil {
		return n, false, err
	}
	return n, true, nil
}

// requestHash identifies a model request by everything that shapes the answer (not the cache hint or the timeout).
func requestHash(r model.Request) string {
	b, _ := json.Marshal(struct {
		Step         string            `json:"step"`
		Tier         model.Tier        `json:"tier"`
		System       string            `json:"system"`
		User         string            `json:"user"`
		MaxTokens    int               `json:"max_tokens"`
		Schema       json.RawMessage   `json:"schema,omitempty"`
		Models       []string          `json:"models,omitempty"`
		StrictModels bool              `json:"strict_models,omitempty"`
		Effort       string            `json:"effort,omitempty"`
		Efforts      map[string]string `json:"efforts,omitempty"`
	}{r.Step, r.Tier, r.System, r.User, r.MaxTokens, r.Schema, r.Models, r.StrictModels, r.Effort, r.Efforts})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// replyKey returns the request's key for this occurrence of it in the pass.
func (cp *dailyCheckpoint) replyKey(r model.Request) string {
	h := requestHash(r)
	cp.mu.Lock()
	cp.occ[h]++
	n := cp.occ[h]
	cp.mu.Unlock()
	return h + "#" + strconv.Itoa(n)
}

func (cp *dailyCheckpoint) lookup(key string) (dailyReply, bool) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	r, ok := cp.replies[key]
	if ok {
		cp.meta.Replayed++
	}
	return r, ok
}

// recordReply keeps a reply before the pass uses it: in the running stage's file, or with Stage 1's replies.
func (cp *dailyCheckpoint) recordReply(key, step string, resp model.Response) {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	rec := dailyCkptRecord{Kind: "reply", Key: key, Step: step, Text: resp.Text, Model: resp.Model, At: cp.now().UTC().Format(time.RFC3339)}
	cp.replies[key] = dailyReply{text: resp.Text, model: resp.Model}
	cp.meta.Recorded++
	if cp.stage == "" || cp.stage == DailyStageS1 {
		cp.s1Pending = append(cp.s1Pending, rec)
		return
	}
	cp.appendLocked(cp.stage, rec)
}

// appendLocked appends one record to stage's file and syncs it.
func (cp *dailyCheckpoint) appendLocked(stage string, rec dailyCkptRecord) {
	name := dailyStageFiles[stage]
	if name == "" || cp.failed != nil || cp.closed {
		return
	}
	cp.seq++
	rec.Seq = cp.seq
	b, err := json.Marshal(rec)
	if err == nil {
		b = append(b, '\n')
		err = appendSync(filepath.Join(cp.dir, name), b)
	}
	if err != nil {
		cp.failed = err
		cp.logf("daily %s checkpoint %s not written, the pass goes on without it: %v", cp.day, name, err)
	}
}

func appendSync(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (cp *dailyCheckpoint) writeMetaLocked() error {
	cp.meta.UpdatedAt = cp.now().UTC().Format(time.RFC3339Nano)
	cp.lastMeta = time.Now()
	return store.WriteJSONAtomic(filepath.Join(cp.dir, dailyMetaFile), &cp.meta)
}

func (cp *dailyCheckpoint) saveMetaLocked() {
	if cp.closed {
		return
	}
	if err := cp.writeMetaLocked(); err != nil {
		cp.logf("daily %s checkpoint meta not written: %v", cp.day, err)
	}
}

// begin sets the stage the next replies are recorded for.
func (cp *dailyCheckpoint) begin(stage string) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.stage = stage
	cp.meta.Stage = stage
	cp.saveMetaLocked()
}

// complete records stage as done.
func (cp *dailyCheckpoint) complete(stage string) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if !slices.Contains(cp.meta.CompletedStages, stage) {
		cp.meta.CompletedStages = append(cp.meta.CompletedStages, stage)
	}
	cp.saveMetaLocked()
}

func (cp *dailyCheckpoint) hasCompleted(stage string) bool {
	if cp == nil {
		return false
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.meta.HasCompleted(stage)
}

// setRunID keeps the run's id; a resumed pass keeps the first id so its reports line up.
func (cp *dailyCheckpoint) setRunID(id string) string {
	if cp == nil {
		return id
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.meta.RunID == "" {
		cp.meta.RunID = id
		cp.saveMetaLocked()
	}
	return cp.meta.RunID
}

// progress records Stage 2's unit counts, rewriting meta.json at most every few seconds.
func (cp *dailyCheckpoint) progress(done, total int) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.meta.Done, cp.meta.Total = done, total
	if time.Since(cp.lastMeta) >= dailyMetaThrottle || done == total {
		cp.saveMetaLocked()
	}
}

// unitDone appends Stage 2's record of a finished unit.
func (cp *dailyCheckpoint) unitDone(ref string, doneKeys []string) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.appendLocked(DailyStageS2, dailyCkptRecord{Kind: "unit", Unit: ref, Done: doneKeys, At: cp.now().UTC().Format(time.RFC3339)})
}

// passSummary appends a stage's summary line (Stage 6's report, Stage 4a's counts).
func (cp *dailyCheckpoint) passSummary(stage string, stats map[string]int) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.appendLocked(stage, dailyCkptRecord{Kind: "pass", Stats: stats, At: cp.now().UTC().Format(time.RFC3339)})
}

// stage1 returns what Stage 1 kept for a resumed pass (zero value when nothing was kept).
func (cp *dailyCheckpoint) stage1() dailyStage1 {
	if cp == nil {
		return dailyStage1{}
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return cp.s1
}

// writeStage1 rewrites stage1-triage.json with the triage replies so far and update applied.
func (cp *dailyCheckpoint) writeStage1(complete bool, update func(*dailyStage1)) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.writeStage1Locked(complete, update)
}

func (cp *dailyCheckpoint) writeStage1Locked(complete bool, update func(*dailyStage1)) {
	if cp.closed {
		return
	}
	cp.s1.Version = DailyCheckpointVersion
	cp.s1.Day = cp.day
	if complete {
		cp.s1.Complete = true
	}
	if update != nil {
		update(&cp.s1)
	}
	cp.s1.Replies = slices.Clone(cp.s1Pending)
	cp.s1.At = cp.now().UTC().Format(time.RFC3339)
	if err := store.WriteJSONAtomic(filepath.Join(cp.dir, dailyStage1File), &cp.s1); err != nil {
		cp.logf("daily %s checkpoint %s not written: %v", cp.day, dailyStage1File, err)
	}
}

// writeGather keeps what the signals gather read.
func (cp *dailyCheckpoint) writeGather(g dailyGather) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.closed {
		return
	}
	g.Version, g.Day, g.At = DailyCheckpointVersion, cp.day, cp.now().UTC().Format(time.RFC3339)
	if err := store.WriteJSONAtomic(filepath.Join(cp.dir, dailyStage4aGather), &g); err != nil {
		cp.logf("daily %s checkpoint %s not written: %v", cp.day, dailyStage4aGather, err)
	}
}

// setCommitting marks the Stage 5 write window, the one moment a cutover should wait for.
func (cp *dailyCheckpoint) setCommitting(on bool) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.meta.Committing = on
	cp.saveMetaLocked()
}

func (cp *dailyCheckpoint) markActiveDay() {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.meta.ActiveDayMarked = true
}

// stop records why the pass ended before completing. A cancel is a graceful stop: what was answered is on disk, the
// next pass resumes from it and no failure is counted.
func (cp *dailyCheckpoint) stop(graceful bool, reason string) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if !cp.meta.HasCompleted(DailyStageS1) && len(cp.s1Pending) > 0 {
		cp.writeStage1Locked(false, nil)
	}
	cp.meta.Running = false
	cp.meta.Committing = false
	cp.meta.GracefulStop = graceful
	if graceful {
		cp.meta.StopReason = reason
		cp.meta.LastError = ""
	} else {
		cp.meta.StopReason = ""
		cp.meta.LastError = reason
	}
	cp.saveMetaLocked()
}

// finish removes the completed day's checkpoint and the ones abandoned more than a week ago.
func (cp *dailyCheckpoint) finish() {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	cp.closed = true
	if err := os.RemoveAll(cp.dir); err != nil {
		cp.logf("daily %s checkpoint not removed: %v", cp.day, err)
	}
	root := filepath.Dir(cp.dir)
	pruneDailyCheckpoints(root, cp.now(), cp.logf)
	_ = os.Remove(root) // only when no other day's checkpoint is left
}

// discard drops the checkpoint after the pass wrote part of the day into the state (the model was held or went
// away, or the user paused the background work): the state has moved past the point the recorded replies were asked
// from, so the next pass reads the day again the way it did before checkpoints, reusing what the state kept.
func (cp *dailyCheckpoint) discard(reason string) {
	if cp == nil {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.closed {
		return
	}
	cp.closed = true
	cp.logf("daily %s checkpoint dropped: %s", cp.day, reason)
	if err := os.RemoveAll(cp.dir); err != nil {
		cp.logf("daily %s checkpoint not removed: %v", cp.day, err)
	}
	_ = os.Remove(filepath.Dir(cp.dir))
}

// signalsSideFile is the signals package's side ledger in the data directory.
const signalsSideFile = "signals.json"

const sideAbsent = "absent"

// prepareSignalsSide runs before Stage 4a. The signals run writes its side ledger (signals.json) whether or not the
// stage completes, while the state it belongs with is written only at the commit: a stopped pass would leave the
// side ledger one stage ahead of the state. The first attempt keeps a copy of the file as it was; a later attempt
// puts that copy back, unless something other than the stopped pass wrote the file since (then it is left alone).
func (cp *dailyCheckpoint) prepareSignalsSide(dataDir string) {
	if cp == nil || dataDir == "" {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.closed {
		return
	}
	live := filepath.Join(dataDir, signalsSideFile)
	base := filepath.Join(cp.dir, dailyStage4aSide)
	cur, curHash, err := readSideHash(live)
	if err != nil {
		cp.logf("daily %s signals side ledger not read: %v", cp.day, err)
		return
	}
	if cp.meta.SideBaseline == "" {
		if curHash != sideAbsent {
			if err := writeFileSync(base, cur); err != nil {
				cp.logf("daily %s checkpoint %s not written: %v", cp.day, dailyStage4aSide, err)
				return
			}
		}
		cp.meta.SideBaseline = curHash
		cp.saveMetaLocked()
		return
	}
	if cp.meta.SideAfter == "" || curHash != cp.meta.SideAfter || curHash == cp.meta.SideBaseline {
		return
	}
	if cp.meta.SideBaseline == sideAbsent {
		err = os.Remove(live)
	} else {
		var b []byte
		var h string
		if b, h, err = readSideHash(base); err == nil && h != cp.meta.SideBaseline {
			err = fmt.Errorf("%s does not match its recorded hash", dailyStage4aSide)
		}
		if err == nil {
			err = writeFileSync(live, b)
		}
	}
	if err != nil {
		cp.logf("daily %s signals side ledger not put back: %v", cp.day, err)
		return
	}
	cp.logf("daily %s signals side ledger put back to its state before the day", cp.day)
	cp.meta.SideAfter = ""
	cp.saveMetaLocked()
}

// signalsSideWritten records what Stage 4a's signals run left in the side ledger.
func (cp *dailyCheckpoint) signalsSideWritten(dataDir string) {
	if cp == nil || dataDir == "" {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.closed {
		return
	}
	_, h, err := readSideHash(filepath.Join(dataDir, signalsSideFile))
	if err != nil {
		cp.logf("daily %s signals side ledger not read: %v", cp.day, err)
		return
	}
	cp.meta.SideAfter = h
	cp.saveMetaLocked()
}

func readSideHash(path string) ([]byte, string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, sideAbsent, nil
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:]), nil
}

// writeFileSync replaces path with b through a synced temporary file.
func writeFileSync(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func pruneDailyCheckpoints(root string, now time.Time, logf func(string, ...any)) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cut := now.AddDate(0, 0, -dailyCheckpointKeepDays).Format("2006-01-02")
	for _, e := range ents {
		day, ok := strings.CutPrefix(e.Name(), dailyCheckpointPref)
		if !ok || !e.IsDir() || len(day) != len("2006-01-02") || day >= cut {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			logf("daily checkpoint %s not removed: %v", e.Name(), err)
		}
	}
}

// model wraps m so every reply it gives is recorded before use and every request already answered in this day's
// checkpoint is answered from it. Requests made for the digest step itself are left alone: their answers are kept in
// raw/ by request key and reused from there.
func (cp *dailyCheckpoint) model(m model.Model) model.Model {
	if cp == nil || m == nil {
		return m
	}
	return &ckptModel{inner: m, cp: cp}
}

type ckptModel struct {
	inner model.Model
	cp    *dailyCheckpoint
}

func (m *ckptModel) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	if r.Step == "daily" {
		return m.inner.Complete(ctx, r)
	}
	if err := ctx.Err(); err != nil {
		return model.Response{}, err
	}
	key := m.cp.replyKey(r)
	if rep, ok := m.cp.lookup(key); ok {
		return model.Response{Text: rep.text, Model: rep.model}, nil
	}
	resp, err := m.inner.Complete(ctx, r)
	if err != nil {
		return resp, err
	}
	m.cp.recordReply(key, r.Step, resp)
	return resp, nil
}

// CacheSystemSupported forwards the wrapped model's capability (model.ModelSupportsCacheSystem).
func (m *ckptModel) CacheSystemSupported() bool { return model.ModelSupportsCacheSystem(m.inner) }

// storeUnlockedModel releases the store's lock for the length of each call. Only the goroutine that holds the lock
// may call it; a second call made while one is out runs without touching the lock (the first released it already).
type storeUnlockedModel struct {
	inner model.Model
	st    *store.Store
	busy  sync.Mutex
}

func (m *storeUnlockedModel) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	if !m.busy.TryLock() {
		return m.inner.Complete(ctx, r)
	}
	defer m.busy.Unlock()
	m.st.Unlock()
	defer m.st.Lock()
	return m.inner.Complete(ctx, r)
}

// CacheSystemSupported forwards the wrapped model's capability (model.ModelSupportsCacheSystem).
func (m *storeUnlockedModel) CacheSystemSupported() bool {
	return model.ModelSupportsCacheSystem(m.inner)
}

// DailyCheckpointStatus is what the cutover probe reports about one day's checkpoint.
type DailyCheckpointStatus struct {
	RunningKind      string   `json:"running_kind"`
	Day              string   `json:"day"`
	Stage            string   `json:"stage"`
	CompletedStages  []string `json:"completed_stages"`
	Done             int      `json:"done"`
	Total            int      `json:"total"`
	Pending          bool     `json:"pending"`
	GracefulStop     bool     `json:"graceful_stop"`
	Committing       bool     `json:"committing"`
	SafeToCutover    bool     `json:"safe_to_cutover"`
	EstimatedDrainMS int64    `json:"estimated_drain_ms"`
	LastCheckpointAt string   `json:"last_checkpoint_at,omitempty"`
	CheckpointBytes  int64    `json:"checkpoint_bytes"`
	StateFileBytes   int64    `json:"state_file_bytes"`
	Resumes          int      `json:"resumes,omitempty"`
	Replayed         int      `json:"replayed,omitempty"`
	LastError        string   `json:"last_error,omitempty"`
}

// DailyProbe is the whole answer of the cutover probe: safe when no checkpoint is inside its Stage 5 write.
type DailyProbe struct {
	SafeToCutover    bool                    `json:"safe_to_cutover"`
	EstimatedDrainMS int64                   `json:"estimated_drain_ms"`
	StateFileBytes   int64                   `json:"state_file_bytes"`
	Days             []DailyCheckpointStatus `json:"days"`
}

// ReadDailyProbe reads every day's meta.json under dataDir without any lock: the files are only ever replaced whole.
func ReadDailyProbe(dataDir string) DailyProbe {
	p := DailyProbe{SafeToCutover: true}
	if fi, err := os.Stat(filepath.Join(dataDir, "state.json")); err == nil {
		p.StateFileBytes = fi.Size()
	}
	root := filepath.Join(dataDir, DailyCheckpointRoot)
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		day, ok := strings.CutPrefix(e.Name(), dailyCheckpointPref)
		if !ok || !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		m, err := readDailyMeta(dir)
		if err != nil {
			continue
		}
		st := DailyCheckpointStatus{Day: day, Stage: m.Stage, CompletedStages: slices.Clone(m.CompletedStages), Done: m.Done, Total: m.Total,
			Pending: !m.HasCompleted(DailyStageS6), GracefulStop: m.GracefulStop, Committing: m.Committing,
			LastCheckpointAt: m.UpdatedAt, CheckpointBytes: dirBytes(dir), StateFileBytes: p.StateFileBytes,
			Resumes: m.Resumes, Replayed: m.Replayed, LastError: m.LastError}
		if m.Running {
			st.RunningKind = "daily"
		}
		st.EstimatedDrainMS = dailyDrainEstimate(m, p.StateFileBytes)
		st.SafeToCutover = !m.Running || !m.Committing
		if !st.SafeToCutover {
			p.SafeToCutover = false
		}
		p.EstimatedDrainMS = max(p.EstimatedDrainMS, st.EstimatedDrainMS)
		p.Days = append(p.Days, st)
	}
	sort.Slice(p.Days, func(i, j int) bool { return p.Days[i].Day < p.Days[j].Day })
	return p
}

// dailyDrainEstimate is how long a running pass needs to stop: the drain budget, or the rest of a Stage 5 write
// (sized from state.json at a conservative 64 MiB/s) while one is in progress.
func dailyDrainEstimate(m *DailyCheckpointMeta, stateBytes int64) int64 {
	if !m.Running {
		return 0
	}
	ms := dailyDrainBudget.Milliseconds()
	if m.Committing {
		ms += stateBytes * 1000 / (64 << 20)
	}
	return ms
}

func dirBytes(dir string) int64 {
	var n int64
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			n += fi.Size()
		}
	}
	return n
}

// PendingDailyCheckpoint reports whether day has a checkpoint whose pass has not completed Stage 6, and whether its
// commit (Stage 5) is already done, so only the stance pass is left.
func PendingDailyCheckpoint(dataDir, day string) (pending, committed bool) {
	if dataDir == "" || day == "" {
		return false, false
	}
	m, err := readDailyMeta(DailyCheckpointDir(dataDir, day))
	if err != nil || m.Day != day || m.PromptVer != schema.DailyPrompt || m.Ruleset != schema.Ruleset {
		return false, false
	}
	return !m.HasCompleted(DailyStageS6), m.HasCompleted(DailyStageS5)
}

// CommittedDailyCheckpointDays lists the days whose commit is done but whose stance pass is not.
func CommittedDailyCheckpointDays(dataDir string) []string {
	var out []string
	ents, _ := os.ReadDir(filepath.Join(dataDir, DailyCheckpointRoot))
	for _, e := range ents {
		day, ok := strings.CutPrefix(e.Name(), dailyCheckpointPref)
		if !ok || !e.IsDir() {
			continue
		}
		if pending, committed := PendingDailyCheckpoint(dataDir, day); pending && committed {
			out = append(out, day)
		}
	}
	sort.Strings(out)
	return out
}
