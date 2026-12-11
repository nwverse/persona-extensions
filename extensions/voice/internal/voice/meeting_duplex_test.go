package voice

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func continuousMeetingStart(rec, sid string, more map[string]any) map[string]any {
	extra := map[string]any{"continuous": true}
	for k, v := range more {
		extra[k] = v
	}
	return meetingStart(rec, sid, extra)
}

// Continuous online meeting calls advertise meeting_duplex, declare delegate_task and remain_silent,
// forward room audio without talk gates or silence filler, and delegate directly to the meeting's bound room.
func TestContinuousMeetingStreamsAudioAndDelegatesToRoom(t *testing.T) {
	hub := roomHub(t)
	hub.reply = func(string) string { return "The Q3 roadmap ships next Friday." }
	up := boundUpstream(t, true)
	pl := testPlugin(t, Config{
		Owner: "Alex",
		Notes: "private-owner-note-never-share",
		Providers: []Provider{{
			ID:     "rt",
			URL:    up.url(),
			Models: []string{"m1"},
			Tools:  new(true),
		}},
	}, hub.server(t))

	a := dialApp(t, pl, continuousMeetingStart("rec1", "room1", nil), english)
	ready := a.until(ofType("ready"))
	features, _ := ready["features"].([]any)
	if !slices.Contains(features, any("meeting")) || !slices.Contains(features, any("meeting_duplex")) {
		t.Fatalf("ready features missing meeting_duplex: %v", features)
	}

	start := up.next("session.start")["session"].(map[string]any)
	var names []string
	for _, d := range start["tools"].([]any) {
		names = append(names, d.(map[string]any)["name"].(string))
	}
	if !slices.Equal(names, []string{"delegate_task", "remain_silent"}) {
		t.Fatalf("continuous meeting tools = %v, want [delegate_task remain_silent]", names)
	}
	instructions := start["instructions"].(string)
	for _, want := range []string{
		"Alex's assistant, participating in an online meeting",
		"hear the meeting continuously",
		"remain_silent",
		"delegate_task",
		"Title: 1112 | Design review",
	} {
		if !strings.Contains(instructions, want) {
			t.Errorf("continuous instructions missing %q:\n%s", want, instructions)
		}
	}
	for _, not := range []string{"while holding Talk", "private-owner-note-never-share"} {
		if strings.Contains(instructions, not) {
			t.Errorf("continuous instructions should not contain %q:\n%s", not, instructions)
		}
	}

	// Send room PCM directly without talk frames; it must pass straight through with zero silence filler.
	roomChunk := pcm(640, 2345)
	if err := a.c.Write(t.Context(), websocket.MessageBinary, roomChunk); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "continuous room audio forwarded", func() bool {
		for _, b := range up.upAudio() {
			if bytes.Equal(b, roomChunk) {
				return true
			}
		}
		return false
	})
	for _, b := range up.upAudio() {
		if silent(b) {
			t.Fatalf("unexpected silence filler frame (%d bytes) in continuous meeting mode", len(b))
		}
	}

	// Asking a question delegates directly to the bound meeting room (not main) with no approval gate.
	a.send(map[string]any{"type": "text", "text": "Persona, when does the Q3 roadmap ship?"})
	m := hub.waitSent(1)
	if m.Session != "room1" || m.Text != "Persona, when does the Q3 roadmap ship?" {
		t.Fatalf("delegated message = %+v, want room1", m)
	}
	a.runStates(m.ID, runDone)
	if got := content(up.nextMatch(on("dlg1"))); !strings.Contains(got, "The Q3 roadmap ships next Friday.") {
		t.Fatalf("delegation result = %q", got)
	}
}

// Calling remain_silent on realtime dialect suppresses the turn cleanly: sends function_call_output
// without response.create, emits zero audio or clear frames, and lets the next turn speak normally.
func TestContinuousMeetingRemainSilentRealtime(t *testing.T) {
	hub := roomHub(t)
	var upConn *websocket.Conn
	var upMu sync.Mutex
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		switch f["type"] {
		case "session.update":
			upMu.Lock()
			upConn = c
			upMu.Unlock()
			u.send(c, map[string]any{"type": "session.updated", "session": map[string]any{}})
		}
	})
	pl := testPlugin(t, Config{
		Owner: "Alex",
		Providers: []Provider{{
			ID:      "rt",
			URL:     up.url(),
			Dialect: DialectRealtime,
			Models:  []string{"gpt-realtime"},
			Tools:   new(true),
		}},
	}, hub.server(t))

	a := dialApp(t, pl, continuousMeetingStart("rec1", "room1", nil), english)
	a.until(ofType("ready"))

	upMu.Lock()
	c := upConn
	upMu.Unlock()

	// Unrelated human banter triggers response.created -> remain_silent tool call -> trailing text/audio -> response.done.
	up.send(c, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_silent"}})
	up.send(c, map[string]any{
		"type":      "response.function_call_arguments.done",
		"call_id":   "call_silent_1",
		"name":      "remain_silent",
		"arguments": `{"reason":"participants chatting with each other"}`,
	})
	// Even if late audio or transcript deltas arrive for the silenced response, they must be dropped.
	up.send(c, map[string]any{
		"type":  "response.output_audio.delta",
		"delta": base64.StdEncoding.EncodeToString(pcm(960, 777)),
	})
	up.send(c, map[string]any{
		"type":  "response.output_audio_transcript.delta",
		"delta": "should never appear",
	})
	up.send(c, map[string]any{"type": "response.done", "response": map[string]any{"id": "resp_silent", "status": "completed"}})

	// Upstream must receive function_call_output for call_silent_1 and NO response.create.
	waitFor(t, "quiet function_call_output sent", func() bool {
		up.mu.Lock()
		defer up.mu.Unlock()
		for _, f := range up.got {
			if f["type"] == "conversation.item.create" {
				if item, _ := f["item"].(map[string]any); item != nil &&
					item["type"] == "function_call_output" && item["call_id"] == "call_silent_1" {
					return true
				}
			}
		}
		return false
	})

	// Next turn where someone addresses Persona must speak normally.
	up.send(c, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_speak"}})
	up.send(c, map[string]any{
		"type":  "response.output_audio.delta",
		"delta": base64.StdEncoding.EncodeToString(taggedPCM(480, 3210)),
	})
	up.send(c, map[string]any{
		"type":  "response.output_audio_transcript.delta",
		"delta": "It ships Friday.",
	})
	up.send(c, map[string]any{"type": "response.done", "response": map[string]any{"id": "resp_speak", "status": "completed"}})

	fr := <-a.audio
	if tag := int16(binary.LittleEndian.Uint16(fr[:2])); tag != 3210 {
		t.Fatalf("first audio tag = %d, want 3210 (silenced turn leaked audio)", tag)
	}
	f := a.until(finalLine("assistant", "It ships Friday."))
	if strings.Contains(fmt.Sprint(f["text"]), "should never appear") {
		t.Fatalf("silenced text leaked into transcript: %v", f)
	}

	up.mu.Lock()
	for _, sent := range up.got {
		if sent["type"] == "response.create" {
			up.mu.Unlock()
			t.Fatalf("remain_silent must not send response.create: %v", sent)
		}
	}
	up.mu.Unlock()

	a.mu.Lock()
	if a.types["clear"] {
		a.mu.Unlock()
		t.Fatal("remain_silent before audio must not send clear")
	}
	a.mu.Unlock()
}

// When TTS already started synthesizing and the model calls remain_silent, streaming TTS is cancelled
// immediately and clear + reply:end are emitted; subsequent barge-in in continuous meeting also cuts TTS.
func TestContinuousMeetingRemainSilentAndBargeInWithTTS(t *testing.T) {
	stalled := make(chan struct{}, 2)
	cancelled := make(chan struct{}, 2)
	ttsSrv := newMockTTSServer(t, `{"voices":["af_heart"]}`, func(w http.ResponseWriter, r *http.Request, req ttsSpeechRequest) {
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("X-Audio-Sample-Rate", "24000")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		switch {
		case strings.Contains(req.Input, "False start") || strings.Contains(req.Input, "Long answer"):
			_, _ = w.Write(taggedPCM(480*4, 1234))
			fl.Flush()
			select {
			case stalled <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case cancelled <- struct{}{}:
			default:
			}
		default:
			_, _ = w.Write(taggedPCM(480, 4321))
			fl.Flush()
		}
	})

	hub := roomHub(t)
	var upConn *websocket.Conn
	var upMu sync.Mutex
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		if f["type"] == "session.start" {
			upMu.Lock()
			upConn = c
			upMu.Unlock()
			u.send(c, map[string]any{"type": "session.started", "session": map[string]any{"output_modalities": []string{"text"}}})
		}
	})

	pl := ttsPlugin(t, up, ttsSrv, hub.server(t), func(cfg *Config) {
		cfg.Providers[0].Tools = new(true)
	})
	a := dialApp(t, pl, continuousMeetingStart("rec1", "room1", nil), english)
	a.until(ofType("ready"))

	upMu.Lock()
	c := upConn
	upMu.Unlock()

	// 1) Model starts outputting text (triggers TTS), then calls remain_silent -> cancels TTS + clear + reply:end.
	up.send(c, replyLifecycleEvent("r_false", "response.created"))
	up.send(c, map[string]any{"type": "response.event", "delegation_id": "r_false", "event": map[string]any{
		"type": "response.output_text.delta", "delta": "False start that should be aborted.",
	}})
	select {
	case <-stalled:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first TTS stream")
	}
	a.heardAudio()
	a.until(func(f map[string]any) bool { return f["type"] == "reply" && f["state"] == replyStart })

	up.send(c, map[string]any{
		"type":          "response.event",
		"delegation_id": "dlg_s1",
		"event": map[string]any{
			"type":      "function_call",
			"call_id":   "call_s1",
			"name":      "remain_silent",
			"arguments": `{"reason":"not addressed to me"}`,
		},
	})
	up.send(c, replyLifecycleEvent("r_false", "response.completed"))

	var seq []string
	for len(seq) < 2 {
		f := a.until(func(f map[string]any) bool { return f["type"] == "clear" || f["type"] == "reply" })
		seq = append(seq, fmt.Sprintf("%s:%v", f["type"], f["state"]))
	}
	if !slices.Equal(seq, []string{"clear:<nil>", "reply:end"}) {
		t.Fatalf("remain_silent cut sequence = %v, want [clear:<nil> reply:end]", seq)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("TTS stream was not cancelled on remain_silent")
	}
	for len(a.audio) > 0 {
		<-a.audio
	}

	// 2) Model gives a real answer, then a meeting participant barges in (continuous audio, no talk frame needed).
	up.send(c, replyLifecycleEvent("r_real", "response.created"))
	up.send(c, map[string]any{"type": "response.event", "delegation_id": "r_real", "event": map[string]any{
		"type": "response.output_text.delta", "delta": "Long answer to interrupt mid-sentence.",
	}})
	up.send(c, replyLifecycleEvent("r_real", "response.completed"))
	select {
	case <-stalled:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second TTS stream")
	}
	a.heardAudio()
	a.until(func(f map[string]any) bool { return f["type"] == "reply" && f["state"] == replyStart })

	// Participant speaks continuously over Persona's TTS playback without sending any talk frame.
	a.speak(300*time.Millisecond, true)
	a.speak(60*time.Millisecond, false)
	a.speak(240*time.Millisecond, true)

	seq = nil
	for len(seq) < 2 {
		f := a.until(func(f map[string]any) bool { return f["type"] == "clear" || f["type"] == "reply" })
		seq = append(seq, fmt.Sprintf("%s:%v", f["type"], f["state"]))
	}
	if !slices.Equal(seq, []string{"clear:<nil>", "reply:end"}) {
		t.Fatalf("barge-in sequence = %v, want [clear:<nil> reply:end]", seq)
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("TTS stream was not cancelled on continuous barge-in")
	}
	for len(a.audio) > 0 {
		<-a.audio
	}

	// 3) Room chatter (evUser final caption) must NOT arm the silence nudge in a continuous meeting.
	up.send(c, map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "Let's grab coffee after this."})
	up.send(c, replyLifecycleEvent("r_after", "response.created"))
	up.send(c, map[string]any{"type": "response.event", "delegation_id": "r_after", "event": map[string]any{
		"type": "response.output_text.delta", "delta": "Short follow-up.",
	}})
	up.send(c, replyLifecycleEvent("r_after", "response.completed"))
	fr := <-a.audio
	if tag := int16(binary.LittleEndian.Uint16(fr[:2])); tag != 4321 {
		t.Fatalf("follow-up audio tag = %d, want 4321", tag)
	}
}

// Room speech captions in a continuous meeting never mark an answer as owed (no unprompted nudges).
func TestContinuousMeetingNeverOwesAnswerForRoomChatter(t *testing.T) {
	c := &conversation{
		meeting: &meetingCall{recording: "rec1", continuous: true},
		ready:   true,
	}
	c.userLineDone(time.Now().Add(-time.Second))
	if !c.owed.at.IsZero() {
		t.Fatalf("continuous meeting armed owedAnswer on room speech: %+v", c.owed)
	}
	// Even if owed is set for non-result, nudgeDue stays false in continuous mode.
	c.owe(time.Now().Add(-time.Minute), owedCaption, false)
	if c.nudgeDue(time.Now()) {
		t.Fatal("nudgeDue returned true for room chatter in continuous meeting")
	}
}

// When an earlier completed reply is still synthesizing or playing via streaming TTS and a new
// response immediately calls remain_silent without emitting text, the earlier reply must finish
// speaking without TTS cancellation or a clear frame.
func TestContinuousMeetingRemainSilentPreservesEarlierTTS(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cancelled := make(chan struct{}, 1)
	ttsSrv := newMockTTSServer(t, `{"voices":["af_heart"]}`, func(w http.ResponseWriter, r *http.Request, req ttsSpeechRequest) {
		w.Header().Set("Content-Type", "audio/pcm")
		w.Header().Set("X-Audio-Sample-Rate", "24000")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		_, _ = w.Write(taggedPCM(480*4, 1111))
		fl.Flush()
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			_, _ = w.Write(taggedPCM(480*2, 2222))
			fl.Flush()
		case <-r.Context().Done():
			select {
			case cancelled <- struct{}{}:
			default:
			}
		}
	})

	hub := roomHub(t)
	var upConn *websocket.Conn
	var upMu sync.Mutex
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		if f["type"] == "session.start" {
			upMu.Lock()
			upConn = c
			upMu.Unlock()
			u.send(c, map[string]any{"type": "session.started", "session": map[string]any{"output_modalities": []string{"text"}}})
		}
	})

	pl := ttsPlugin(t, up, ttsSrv, hub.server(t), func(cfg *Config) {
		cfg.Providers[0].Tools = new(true)
	})
	a := dialApp(t, pl, continuousMeetingStart("rec1", "room1", nil), english)
	a.until(ofType("ready"))

	upMu.Lock()
	c := upConn
	upMu.Unlock()

	// 1) Earlier reply completes text generation while its TTS synthesis is still streaming.
	up.send(c, replyLifecycleEvent("r_first", "response.created"))
	up.send(c, map[string]any{"type": "response.event", "delegation_id": "r_first", "event": map[string]any{
		"type": "response.output_text.delta", "delta": "Earlier answer still speaking.",
	}})
	up.send(c, replyLifecycleEvent("r_first", "response.completed"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for earlier reply TTS stream to start")
	}
	a.heardAudio()
	a.until(func(f map[string]any) bool { return f["type"] == "reply" && f["state"] == replyStart })

	// 2) Unrelated room audio opens a new reply that immediately calls remain_silent with no text.
	up.send(c, replyLifecycleEvent("r_silent", "response.created"))
	up.send(c, map[string]any{
		"type":          "response.event",
		"delegation_id": "dlg_silent_keep",
		"event": map[string]any{
			"type":      "function_call",
			"call_id":   "call_silent_keep",
			"name":      "remain_silent",
			"arguments": `{"reason":"background chatter while earlier reply is still playing"}`,
		},
	})
	// Late text on the silenced turn must still be dropped without cutting the earlier reply.
	up.send(c, map[string]any{"type": "response.event", "delegation_id": "r_silent", "event": map[string]any{
		"type": "response.output_text.delta", "delta": "Silenced turn text must be dropped.",
	}})
	up.send(c, replyLifecycleEvent("r_silent", "response.completed"))

	// Wait until remain_silent has been processed and replied upstream.
	_ = up.nextMatch("remain_silent reply", func(f map[string]any) bool {
		return f["type"] == "session.thinking.append" && f["delegation_id"] == "dlg_silent_keep"
	})

	// 3) Let the earlier reply's TTS stream finish and verify it was never cancelled or cleared.
	close(release)
	select {
	case <-cancelled:
		t.Fatal("remain_silent cancelled earlier completed reply's TTS stream")
	default:
	}

	gotTail := false
	deadline := time.After(5 * time.Second)
	for !gotTail {
		select {
		case fr := <-a.audio:
			if len(fr) >= 2 && int16(binary.LittleEndian.Uint16(fr[:2])) == 2222 {
				gotTail = true
			}
		case <-cancelled:
			t.Fatal("remain_silent cancelled earlier completed reply's TTS stream")
		case <-deadline:
			t.Fatal("timed out waiting for tail audio of earlier reply")
		}
	}
	a.until(func(f map[string]any) bool { return f["type"] == "reply" && f["state"] == replyEnd })

	a.mu.Lock()
	cleared := a.types["clear"]
	a.mu.Unlock()
	if cleared {
		t.Fatal("remain_silent emitted clear frame while earlier completed reply was speaking")
	}
}
