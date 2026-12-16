package adbnode

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/persona-adb/internal/adbwire"
)

// TextOptions drives the verified Chinese-input flow.
type TextOptions struct {
	Serial string
	Text   string
	// X/Y is the target field center. When zero, the flow skips the initial
	// tap and long-press at a caller-supplied coordinate is required by the
	// menu path.
	X int
	Y int
	// LongPressMs overrides the default press duration.
	LongPressMs int
	// TryKey279First attempts KEYCODE_PASTE before the long-press menu. It is
	// off by default for the known Xianyu custom field (279 is a no-op there).
	TryKey279First bool
	// UseADBKeyboard enables the ADBKeyboard broadcast fallback.
	UseADBKeyboard bool
	TimeoutS       int
}

// TextReport is the structured outcome of the input flow.
type TextReport struct {
	adbwire.Result
	Clipboard string       `json:"clipboard_method,omitempty"`
	Path      string       `json:"path"` // menu|key279|adbkeyboard|failed
	Menu      *menuTarget  `json:"menu,omitempty"`
	Steps     []StepRecord `json:"steps,omitempty"`
}

// StepRecord records one internal step for audit/debugging.
type StepRecord struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// InputText runs the ordered fallback chain. The primary path is the verified
// 12-16 procedure: clipboard -> long-press field -> tap system Paste menu.
func (r *Runner) InputText(ctx context.Context, opt TextOptions) TextReport {
	rep := TextReport{Path: "failed"}
	if strings.TrimSpace(opt.Text) == "" {
		rep.Result = adbwire.Result{OK: false, Error: "bad_args", Message: "text is empty"}
		return rep
	}
	if opt.X <= 0 || opt.Y <= 0 {
		rep.Result = adbwire.Result{OK: false, Error: "bad_args", Message: "x/y target coordinates are required for the long-press menu path"}
		return rep
	}

	// Step 1: clipboard.
	cb := r.SetClipboard(ctx, opt.Serial, opt.Text)
	rep.Clipboard = cb.Method
	rep.Steps = append(rep.Steps, StepRecord{Name: "clipboard", OK: cb.OK, Detail: cb.Message})
	if !cb.OK {
		// Without a phone-side clipboard the menu path cannot paste; try IME.
		if opt.UseADBKeyboard {
			return r.inputViaADBKeyboard(ctx, opt, rep)
		}
		rep.Result = cb.Result
		return rep
	}

	// Optional fast path for standard fields.
	if opt.TryKey279First {
		k := r.Key(ctx, opt.Serial, 279)
		rep.Steps = append(rep.Steps, StepRecord{Name: "key279", OK: k.OK})
		if k.OK {
			rep.Path = "key279"
			rep.Result = adbwire.Result{OK: true, ExitCode: 0}
			return rep
		}
	}

	// Step 2: focus the field, then long-press.
	tap := r.Tap(ctx, opt.Serial, opt.X, opt.Y)
	rep.Steps = append(rep.Steps, StepRecord{Name: "focus_tap", OK: tap.OK, Detail: tap.Message})
	if err := r.Sleep(ctx, 250*time.Millisecond); err != nil {
		rep.Result = adbwire.Result{OK: false, Error: "canceled", Message: err.Error()}
		return rep
	}
	lp := r.LongPress(ctx, opt.Serial, opt.X, opt.Y, opt.LongPressMs)
	rep.Steps = append(rep.Steps, StepRecord{Name: "long_press", OK: lp.OK, Detail: lp.Message})
	if !lp.OK {
		rep.Result = lp
		return rep
	}

	// Step 3: wait for the system action menu, then locate Paste in the tree.
	if err := r.Sleep(ctx, pasteMenuWait); err != nil {
		rep.Result = adbwire.Result{OK: false, Error: "canceled", Message: err.Error()}
		return rep
	}
	xmlRes := r.UIXML(ctx, opt.Serial)
	rep.Steps = append(rep.Steps, StepRecord{Name: "ui_dump", OK: xmlRes.OK, Detail: clip(xmlRes.Message, 160)})
	if !xmlRes.OK {
		rep.Result = xmlRes
		return rep
	}
	menu, menuErr := FindPasteMenu(xmlRes.Stdout)
	if menuErr != nil {
		rep.Steps = append(rep.Steps, StepRecord{Name: "find_paste_menu", OK: false, Detail: menuErr.Error()})
		// Retry once: some ROMs render the menu slightly later.
		if sleepErr := r.Sleep(ctx, 700*time.Millisecond); sleepErr == nil {
			xml2 := r.UIXML(ctx, opt.Serial)
			if xml2.OK {
				if m2, e2 := FindPasteMenu(xml2.Stdout); e2 == nil {
					menu = m2
					menuErr = nil
				}
			}
		}
		if menuErr != nil {
			rep.Result = adbwire.Result{
				OK: false, Error: "paste_menu_not_found",
				Message: "long-press did not expose a Paste menu; the field may not be focused or the ROM menu differs",
			}
			if opt.UseADBKeyboard {
				return r.inputViaADBKeyboard(ctx, opt, rep)
			}
			return rep
		}
	}
	rep.Menu = menu
	rep.Steps = append(rep.Steps, StepRecord{Name: "find_paste_menu", OK: true, Detail: fmt.Sprintf("%s@%d,%d", menu.Label, menu.X, menu.Y)})

	// Step 4: tap the menu item.
	pt := r.Tap(ctx, opt.Serial, menu.X, menu.Y)
	rep.Steps = append(rep.Steps, StepRecord{Name: "tap_paste", OK: pt.OK, Detail: pt.Message})
	if !pt.OK {
		rep.Result = pt
		return rep
	}
	if err := r.Sleep(ctx, 500*time.Millisecond); err != nil {
		rep.Result = adbwire.Result{OK: false, Error: "canceled", Message: err.Error()}
		return rep
	}
	rep.Path = "menu"
	rep.Result = adbwire.Result{OK: true, ExitCode: 0}
	return rep
}

// inputViaADBKeyboard sends base64 text through the ADBKeyboard broadcast.
// The IME must already be installed and selected; the hub/tool setup guides
// the owner through that once.
func (r *Runner) inputViaADBKeyboard(ctx context.Context, opt TextOptions, rep TextReport) TextReport {
	b64 := B64(opt.Text)
	cmd := fmt.Sprintf("am broadcast -a ADB_INPUT_B64 --es msg %s", shellSingleQuote(b64))
	res := r.Shell(ctx, opt.Serial, []string{cmd}, 20, 4096)
	rep.Steps = append(rep.Steps, StepRecord{Name: "adbkeyboard", OK: res.OK, Detail: clip(res.Stdout+res.Stderr, 200)})
	if res.OK && !strings.Contains(strings.ToLower(res.Stdout), "result=-1") {
		rep.Path = "adbkeyboard"
		rep.Result = adbwire.Result{OK: true, ExitCode: 0}
		return rep
	}
	rep.Path = "failed"
	rep.Result = adbwire.Result{OK: false, Error: "adbkeyboard_failed", Message: "ADBKeyboard broadcast failed; install/select the ADBKeyboard IME or use the long-press menu path"}
	return rep
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
