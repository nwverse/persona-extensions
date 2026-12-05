package history

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// DayFingerprint is one row of history/dayfp/YYYY-MM.jsonl: the content fingerprint of one
// chat day at scan time. The log is append-only; the latest record for a (chat, day) is the
// previous known fingerprint. A new fingerprint is appended only when the day is first seen
// or its fingerprint changes, so the log doubles as a change history.
type DayFingerprint struct {
	Chat        string `json:"chat"`
	Day         string `json:"day"`
	Lines       int    `json:"lines"`
	Fingerprint string `json:"fingerprint"`
	// Bytes is the total UTF-8 byte length of the canonical lines, used for the nightly
	// read-byte budget accounting.
	Bytes      int    `json:"bytes"`
	ComputedAt string `json:"computed_at,omitempty"`
}

// CanonicalDayLines normalizes kb.day messages into the stable ordered line list used for
// fingerprinting: CRLF/CR become LF, trailing spaces/tabs on every physical line are trimmed,
// and each message's outer whitespace is removed. Empty messages are dropped. The order is
// the KB's message order, so both tail appends and middle insertions change the hash.
func CanonicalDayLines(messages []KBMessage) []string {
	lines := make([]string, 0, len(messages))
	for _, m := range messages {
		text := strings.ReplaceAll(m.Text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		parts := strings.Split(text, "\n")
		for i := range parts {
			parts[i] = strings.TrimRight(parts[i], " \t")
		}
		text = strings.TrimSpace(strings.Join(parts, "\n"))
		if text != "" {
			lines = append(lines, text)
		}
	}
	return lines
}

// FingerprintDay builds the fingerprint record for a day from its canonical lines. The hash
// covers every canonical line followed by a newline (a length-free framing that still makes
// line-boundary edits visible).
func FingerprintDay(chat, day string, lines []string, now time.Time) DayFingerprint {
	h := sha256.New()
	nbytes := 0
	for _, line := range lines {
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{'\n'})
		nbytes += len(line)
	}
	return DayFingerprint{
		Chat:        chat,
		Day:         day,
		Lines:       len(lines),
		Fingerprint: hex.EncodeToString(h.Sum(nil)),
		Bytes:       nbytes,
		ComputedAt:  now.UTC().Format(time.RFC3339Nano),
	}
}

// LatestDayFingerprint streams the month fingerprint log for day and returns the last record
// matching (chat, day). A missing log or no matching record yields (nil, false, nil).
func LatestDayFingerprint(log *AppendOnlyLog, chat, day string) (*DayFingerprint, bool, error) {
	var latest *DayFingerprint
	err := log.Stream(func(line []byte) error {
		var rec DayFingerprint
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		if rec.Chat == chat && rec.Day == day {
			latest = &rec
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if latest == nil {
		return nil, false, nil
	}
	return latest, true, nil
}
