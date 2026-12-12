"""Animator: turns time, speech analysis and control messages into one FrameState per video frame.

Everything is indexed by the session's render index n (one per video frame, 25 per second). Control messages are
scheduled at a render index (the service converts the reply-audio anchor of contract section 3 into one), so the
animator never needs wall-clock time and a frame can be reproduced from the same inputs.

Motion layers (all continuous, so switching between speech and rest never jumps):
- idle: breathing (sine, per-session period), sway (two incommensurate sines on roll, a slow drift), small yaw
  wander, gaze saccades held 1.2-3.5 s (packs with an iris);
- blinks: random intervals (3-6 s), sometimes double, one soon after a reply ends, also while speaking;
- speech: the mouth shape from the VisemeAnalyzer, a pitch bob on emphasis (rising loudness), slow yaw/roll
  targets that change every 1.5-3.5 s, eyes back toward the viewer;
- expressions (avatar controls v1): smile, surprised, thinking, blink, nod, tilt, eyes_wide (+ neutral). Each has an
  envelope (ease in, hold, ease out; duration_ms includes both eases), a built-in motion preset and the pack's look
  (sprites, overlays, deformers). Several may run at once: continuous channels add up within limits, sprite channels
  (eye state, brows, mouth at rest) come from the strongest running expression;
- variants: a cross-fade from one appearance variant to another over k frames (0 = cut on a frame boundary).
"""
from __future__ import annotations

import math
import random
from dataclasses import dataclass, field

from .state import FrameState

# Avatar controls v1: the expressions in their listed order
CONTRACT_EXPRESSIONS = ("smile", "surprised", "thinking", "blink", "nod", "tilt", "eyes_wide")

# Avatar controls v1 default durations: the whole duration including the eases, ms
DEFAULT_DURATION_MS = {"smile": 2500, "surprised": 1200, "thinking": 3000, "blink": 300, "nod": 800,
                       "tilt": 2000, "eyes_wide": 1200}
HOLD_MAX_S = 30.0  # duration_ms 0: hold until replaced, cancelled or 30 s

# Built-in motion per expression at intensity 1 (the pack's look adds sprites/overlays/deformers on top).
# head: roll (deg, + = clockwise), pitch (px, + = down), yaw (-1..1), lift (px, + = up); gaze (x, y) in -1..1.
MOTION = {
    "smile": {"roll": 1.0, "pitch": 1.0},
    "surprised": {"lift": 3.0, "pitch": -1.5},
    "thinking": {"roll": -3.5, "yaw": -0.25, "gaze": (0.6, -0.7)},
    "eyes_wide": {"lift": 1.0},
    "tilt": {"roll": 6.0},
}
# Default looks when the pack gives none but has the sprites they need
DEFAULT_LOOKS = {
    "smile": {"eyes": "smile", "mouth_rest": "smile", "overlays": {"blush": 0.8}, "deform": {"smile_corners": 1.0}},
    "surprised": {"eyes": "wide", "brows": "up"},
    "thinking": {"brows": "knit"},
    "eyes_wide": {"eyes": "wide", "brows": "up"},
}
ATTACK_S = {"blink": 0.06, "nod": 0.0}
RELEASE_S = {"blink": 0.12, "nod": 0.0}
LIMITS = {"roll": 8.0, "pitch": 8.0, "yaw": 0.6, "lift": 5.0}

IDLE_DEFAULTS = {
    "blink_every_s": [3.0, 6.0],       # pause between blinks, uniform
    "double_blink": 0.15,              # chance a blink is a double blink
    "first_blink_s": [1.0, 2.5],       # first blink after the session starts
    "blink_after_reply_s": [0.4, 1.4], # a blink soon after a reply, as people do at a pause
    "breath_period_s": [3.6, 4.8],     # per session
    "breath_speech": 0.6,              # breathing amplitude while speaking (relative)
    "sway_roll_deg": 0.6,              # idle head sway, two incommensurate sines
    "sway_periods_s": [7.3, 12.1],
    "drift_px": 0.8,                   # whole-character drift
    "drift_period_s": 9.7,
    "yaw_idle": 0.12,                  # idle yaw wander amplitude (-1..1 units)
    "yaw_speech": 0.35,                # speech yaw targets (slight head turn)
    "roll_speech_deg": 1.6,
    "bob_px": 2.2,                     # pitch bob on emphasis while speaking
    "gaze_hold_s": [1.2, 3.5],
    "gaze_idle": [0.35, 0.25],         # saccade range at rest
    "gaze_speech": [0.15, 0.10],       # while speaking: mostly at the viewer
    "hair_lag_frames": 5,              # secondary motion: hair follows the head 200 ms late
    "hair_gain": 0.6,
}

# Blink lid curves, one closure value per frame (renderer: < 0.3 open, < 0.75 half, else closed)
BLINK_FULL = (0.55, 1.0, 1.0, 0.55)
BLINK_SOFT = (0.55, 0.55, 0.55)  # the contract's soft half-close while speaking


def smoothstep(x: float) -> float:
    x = min(1.0, max(0.0, x))
    return x * x * (3.0 - 2.0 * x)


@dataclass
class Expr:
    name: str
    intensity: float
    start: int                 # render index where the ease-in starts
    end: int                   # render index where it has fully eased out
    attack: int                # frames
    release: int               # frames
    direction: int = 1         # tilt: +1 right (clockwise), -1 left
    look: dict = field(default_factory=dict)
    release_from: int | None = None  # set when it is cancelled/replaced: release starts here

    def weight(self, n: int) -> float:
        if n < self.start or n >= self.end:
            return 0.0
        w = 1.0
        if self.attack > 0:
            w = min(w, smoothstep((n - self.start + 1) / self.attack))
        rel_start = self.end - self.release
        if self.release > 0 and n >= rel_start:
            w = min(w, smoothstep((self.end - n) / self.release))
        return w * self.intensity


class Spring:
    """Critically damped follower: x moves toward a target with time constant tau (s). Uses the exact solution of
    x'' = w^2 (target - x) - 2 w x' over one step, so it is stable and never overshoots at any frame rate."""

    def __init__(self, tau: float, x: float = 0.0):
        self.w, self.x, self.v = 2.0 / max(1e-3, tau), x, 0.0

    def step(self, target: float, dt: float) -> float:
        w = self.w
        c1 = self.x - target
        c2 = self.v + w * c1
        e = math.exp(-w * dt)
        self.x = target + (c1 + c2 * dt) * e
        self.v = (c2 - w * (c1 + c2 * dt)) * e
        return self.x


class Animator:
    def __init__(self, pack, fps: int = 25, seed: int | None = None, variant: int = 0):
        self.pack = pack
        self.fps = fps
        self.dt = 1.0 / fps
        self.rng = random.Random(seed)
        self.n = 0  # render index of the next frame
        self.p = dict(IDLE_DEFAULTS)
        self.p.update({k: v for k, v in (getattr(pack, "idle", None) or {}).items() if k in IDLE_DEFAULTS})
        r = self.rng
        self.breath_period = r.uniform(*self.p["breath_period_s"])
        self.breath_phase = r.uniform(0, 2 * math.pi)
        self.sway_phase = (r.uniform(0, 2 * math.pi), r.uniform(0, 2 * math.pi), r.uniform(0, 2 * math.pi))
        # blinks
        self.blink_seq: list[float] = []
        self.next_blink = self._frames(r.uniform(*self.p["first_blink_s"]))
        # head motion springs (slow, so expression and speech targets blend smoothly)
        self.yaw = Spring(0.45)
        self.roll = Spring(0.5)
        self.pitch = Spring(0.12)
        self.lift = Spring(0.15)
        self.gx, self.gy = Spring(0.05), Spring(0.05)  # saccades are fast
        self.yaw_target, self.roll_target = 0.0, 0.0
        self.next_head_target = 0
        self.gaze_target = (0.0, 0.0)
        self.next_gaze = self._frames(r.uniform(*self.p["gaze_hold_s"]))
        # speech state
        self.speaking = False
        self.level_fast = 0.0
        self.level_slow = 0.0
        # expressions and variants
        self.exprs: list[Expr] = []
        self.tilt_dir = 1
        self.variant = max(0, int(variant))
        self.fade: tuple[int, int, int, int] | None = None  # (from, to, start, frames)
        self.pending_variant: list[tuple[int, int, int]] = []  # (start, to, frames) scheduled switches
        self.hair_hist: list[tuple[float, float]] = []
        self.top_expression = ""
        self.has_iris = bool(getattr(pack, "has_iris", False))
        self.has_hair = bool(getattr(pack, "has_hair", False))
        # The pixel amplitudes here (nods, lifts, bob, drift, hair lag, the pitch/lift limits; also the idle *_px
        # settings) are for the 512 reference and are multiplied by the pack's rig.motion_scale (default
        # min(W, H) / 512), so a pack moves alike at any size, and a working copy cropped and scaled to the output by
        # rig2d.scale (which writes motion_scale x its scale) moves like its source.
        rig = getattr(pack, "rig", None)
        if isinstance(rig, dict) and "motion_scale" in rig:
            self.k = float(rig["motion_scale"])
        else:
            self.k = min(getattr(pack, "size", (512, 512))) / 512.0

    # ------------------------------------------------------------------ helpers
    def _frames(self, seconds: float) -> int:
        return self.n + max(1, int(round(seconds * self.fps)))

    def look(self, name: str) -> dict:
        """The pack's look for an expression, or a default look built from the sprites the pack has."""
        looks = getattr(self.pack, "expressions", None) or {}
        if name in looks:
            return dict(looks[name])
        d = DEFAULT_LOOKS.get(name, {})
        out: dict = {}
        if d.get("eyes") in getattr(self.pack, "eye_states", ()):
            out["eyes"] = d["eyes"]
        if d.get("mouth_rest") in getattr(self.pack, "mouth_shapes", ()):
            out["mouth_rest"] = d["mouth_rest"]
        if d.get("brows") in getattr(self.pack, "brow_states", ()):
            out["brows"] = d["brows"]
        ov = {k: v for k, v in d.get("overlays", {}).items() if k in getattr(self.pack, "overlay_names", ())}
        if ov:
            out["overlays"] = ov
        de = {k: v for k, v in d.get("deform", {}).items() if k in getattr(self.pack, "deformer_names", ())}
        if de:
            out["deform"] = de
        return out

    def supported_expressions(self) -> list[str]:
        """What /health and /launch advertise: motion-only ones always; smile, surprised and eyes_wide only when the
        pack can show them (the contract lists eyes_wide only if it looks right on the portrait)."""
        out = []
        for name in CONTRACT_EXPRESSIONS:
            if name in ("blink", "nod", "tilt", "thinking"):
                out.append(name)
            elif self.look(name):
                out.append(name)
        return out

    # ------------------------------------------------------------------ control API
    def expression(self, name: str, intensity: float = 0.6, duration_ms: int | None = None, start: int | None = None,
                   direction: str | None = None) -> None:
        """Schedules an expression starting at render index start (default: the next frame)."""
        start = self.n if start is None else max(self.n, int(start))
        if name == "neutral":
            for e in self.exprs:
                self._release(e, start)
            return
        if intensity <= 0.0:  # intensity 0 eases that expression out (same as cancel)
            for e in self.exprs:
                if e.name == name:
                    self._release(e, start)
            return
        if name == "blink":
            # one natural blink: a drawn lid close at rest, a soft half-close while speaking (never forced shut)
            self.exprs.append(Expr("blink", 1.0, start, start + len(BLINK_FULL), 0, 0))
            return
        if duration_ms is None:
            duration_ms = DEFAULT_DURATION_MS.get(name, 1500)
        hold = duration_ms == 0
        dur_s = HOLD_MAX_S if hold else duration_ms / 1000.0
        total = max(2, int(round(dur_s * self.fps)))
        # eases: ~20 % / 25 % of the duration within 150-300 / 150-350 ms (contract: ease in ~150-300 ms)
        attack_s = ATTACK_S.get(name, 0.25 if hold else min(0.3, max(0.15, 0.2 * dur_s)))
        release_s = RELEASE_S.get(name, 0.3 if hold else min(0.35, max(0.15, 0.25 * dur_s)))
        attack = min(int(round(attack_s * self.fps)), total // 2)
        release = min(int(round(release_s * self.fps)), total // 2)
        d = 1
        if name == "tilt":
            if direction in ("left", "right"):
                d = 1 if direction == "right" else -1
            else:
                d = self.tilt_dir
                self.tilt_dir = -self.tilt_dir  # default alternates
        # The same name again replaces the running one without a restart jump: the old one releases while the new one
        # eases in from the same start, and the channels take the larger of the two weights.
        for e in self.exprs:
            if e.name == name:
                self._release(e, start)
        self.exprs.append(Expr(name, float(min(1.0, max(0.0, intensity))), start, start + total, attack, release, d,
                               self.look(name)))

    def _release(self, e: Expr, at: int) -> None:
        if e.end <= at:
            return
        if at < e.start:  # not started yet: drop
            e.end = e.start
            return
        rel = e.release if e.release > 0 else max(1, int(0.25 * self.fps))
        e.release_from = at
        e.end = min(e.end, at + rel)
        e.release = min(rel, e.end - e.start)

    def drop_after(self, at: int) -> int:
        """Barge-in (contract section 3): expressions anchored inside the cleared audio that have not started are
        dropped; running ones ease out over their normal release. Returns how many were dropped."""
        dropped = 0
        keep = []
        for e in self.exprs:
            if e.start > at:
                dropped += 1
                continue
            if e.name != "blink":
                self._release(e, at)
            keep.append(e)
        self.exprs = keep
        return dropped

    def switch_variant(self, to: int, start: int | None = None, frames: int = 10) -> None:
        start = self.n if start is None else max(self.n, int(start))
        self.pending_variant.append((start, int(to), max(0, int(frames))))
        self.pending_variant.sort()

    def variant_at_end(self) -> int:
        """The variant the session ends up with once every scheduled switch has run."""
        return self.pending_variant[-1][1] if self.pending_variant else (self.fade[1] if self.fade else self.variant)

    def apply_pending_variants_now(self) -> None:
        """A clear: switches anchored inside the cleared audio happen at the clear."""
        self.pending_variant = [(min(s, self.n), t, f) for s, t, f in self.pending_variant]

    def reply_started(self) -> None:
        self.speaking = True
        self.gaze_target = (0.0, 0.0)  # eye contact at the start of a reply
        self.next_head_target = self.n

    def reply_ended(self) -> None:
        if self.speaking:
            self.speaking = False
            # a blink soon after a reply, unless one is due earlier anyway
            self.next_blink = min(self.next_blink, self._frames(self.rng.uniform(*self.p["blink_after_reply_s"])))

    # ------------------------------------------------------------------ per frame
    def step(self, mouth: str = "X", level: float = 0.0) -> FrameState:
        """FrameState for render index self.n, then advances. mouth/level: the VisemeAnalyzer's shape and loudness for
        a speech frame (ignored at rest)."""
        n, dt, p, r = self.n, self.dt, self.p, self.rng
        t = n * dt
        st = FrameState()
        speaking = self.speaking

        # expressions: weights now; drop finished ones
        self.exprs = [e for e in self.exprs if e.end > n]
        weights = [(e, e.weight(n)) for e in self.exprs]
        weights = [(e, w) for e, w in weights if w > 0.0]
        top = max(weights, key=lambda x: x[1], default=(None, 0.0))
        self.top_expression = top[0].name if top[0] is not None else ""  # measurement marker: the strongest running one

        # ---- head motion targets
        if n >= self.next_head_target:
            amp = p["yaw_speech"] if speaking else p["yaw_idle"]
            self.yaw_target = r.uniform(-amp, amp)
            self.roll_target = r.uniform(-1.0, 1.0) * (p["roll_speech_deg"] if speaking else 0.0)
            self.next_head_target = self._frames(r.uniform(1.5, 3.5) if speaking else r.uniform(3.0, 6.0))
        roll_t, yaw_t, pitch_t, lift_t = self.roll_target, self.yaw_target, 0.0, 0.0
        gaze_add = [0.0, 0.0]
        overlays: dict[str, float] = {}
        deform: dict[str, float] = {}
        best_eyes = best_brows = best_mouth = None
        bw_eyes = bw_brows = bw_mouth = 0.0
        blink_soft = False
        for e, w in weights:
            m = MOTION.get(e.name, {})
            roll_t += m.get("roll", 0.0) * w * (e.direction if e.name == "tilt" else 1)
            pitch_t += m.get("pitch", 0.0) * w * self.k
            yaw_t += m.get("yaw", 0.0) * w
            lift_t += m.get("lift", 0.0) * w * self.k
            if "gaze" in m:
                gaze_add[0] += m["gaze"][0] * w
                gaze_add[1] += m["gaze"][1] * w
            if e.name == "nod":
                # one or two small nods: two bumps over the duration (pitch down = positive)
                u = (n - e.start) / max(1, e.end - e.start)
                pitch_t += 5.0 * self.k * e.intensity * math.sin(2 * math.pi * u) ** 2
            if e.name == "blink":
                k = n - e.start
                if speaking:
                    blink_soft = True
                elif k < len(BLINK_FULL) and not self.blink_seq:
                    self.blink_seq = list(BLINK_FULL[k:])
                continue
            look = e.look
            if "gaze" in look:
                gaze_add[0] += look["gaze"][0] * w
                gaze_add[1] += look["gaze"][1] * w
            for k, v in look.get("overlays", {}).items():
                overlays[k] = min(1.0, overlays.get(k, 0.0) + v * w)
            for k, v in look.get("deform", {}).items():
                deform[k] = min(1.5, deform.get(k, 0.0) + v * w)
            hd = look.get("head", {})
            roll_t += hd.get("roll_deg", 0.0) * w
            pitch_t += hd.get("pitch_px", 0.0) * w
            yaw_t += hd.get("yaw", 0.0) * w
            lift_t += hd.get("lift_px", 0.0) * w
            if look.get("eyes") and w > bw_eyes:
                best_eyes, bw_eyes = look["eyes"], w
            if look.get("brows") and w > bw_brows:
                best_brows, bw_brows = look["brows"], w
            if look.get("mouth_rest") and w > bw_mouth:
                best_mouth, bw_mouth = look["mouth_rest"], w

        # ---- speech: emphasis bob from the loudness envelope
        if speaking:
            lv = max(0.0, min(1.0, level))
            self.level_fast += (lv - self.level_fast) * 0.5
            self.level_slow += (lv - self.level_slow) * 0.08
            pitch_t += p["bob_px"] * self.k * max(0.0, self.level_fast - self.level_slow) * 2.5
        else:
            self.level_fast *= 0.8
            self.level_slow *= 0.95

        # idle sway: two incommensurate sines on roll, a slow drift
        s1, s2 = p["sway_periods_s"]
        roll_sway = p["sway_roll_deg"] * (0.6 * math.sin(2 * math.pi * t / s1 + self.sway_phase[0])
                                          + 0.4 * math.sin(2 * math.pi * t / s2 + self.sway_phase[1]))
        st.head_roll = max(-LIMITS["roll"], min(LIMITS["roll"], self.roll.step(roll_t, dt) + roll_sway))
        st.head_yaw = max(-LIMITS["yaw"], min(LIMITS["yaw"], self.yaw.step(yaw_t, dt)))
        lp, ll = LIMITS["pitch"] * self.k, LIMITS["lift"] * self.k
        st.head_pitch = max(-lp, min(lp, self.pitch.step(pitch_t, dt)))
        st.head_lift = max(-ll, min(ll, self.lift.step(lift_t, dt)))
        dx = p["drift_px"] * self.k * math.sin(2 * math.pi * t / p["drift_period_s"] + self.sway_phase[2])
        st.shift = (dx, 0.0)
        st.breath = math.sin(2 * math.pi * t / self.breath_period + self.breath_phase) * (
            p["breath_speech"] if speaking else 1.0)

        # ---- gaze (packs with an iris): saccades held 1.2-3.5 s
        if self.has_iris:
            if n >= self.next_gaze:
                gr = p["gaze_speech"] if speaking else p["gaze_idle"]
                self.gaze_target = (r.uniform(-gr[0], gr[0]), r.uniform(-gr[1], gr[1]))
                self.next_gaze = self._frames(r.uniform(*p["gaze_hold_s"]))
            gx = max(-1.0, min(1.0, self.gaze_target[0] + gaze_add[0]))
            gy = max(-1.0, min(1.0, self.gaze_target[1] + gaze_add[1]))
            st.gaze = (self.gx.step(gx, dt), self.gy.step(gy, dt))

        # ---- blinks (natural ones keep going while speaking)
        if not self.blink_seq and n >= self.next_blink:
            self.blink_seq = list(BLINK_FULL)
            if r.random() < p["double_blink"]:
                self.blink_seq += [0.0, 0.0] + list(BLINK_FULL)
            self.next_blink = self._frames(r.uniform(*p["blink_every_s"]))
        lid = self.blink_seq.pop(0) if self.blink_seq else 0.0
        if blink_soft:
            lid = max(lid, BLINK_SOFT[0])
        st.eyes = lid
        if best_eyes and bw_eyes >= 0.3:
            st.eye_open_state = best_eyes
        if best_brows and bw_brows >= 0.3:
            st.brows = best_brows

        # ---- mouth: the audio while speaking; the expression's rest shape (e.g. a closed smile) otherwise
        rest = best_mouth if (best_mouth and bw_mouth >= 0.35) else "X"
        st.mouth = (mouth if mouth != "X" else rest) if speaking else rest
        st.overlays = overlays
        st.deform = deform

        # ---- secondary motion: hair follows the head a few frames late
        if self.has_hair:
            hx = (st.head_yaw * 6.0 + math.radians(st.head_roll) * 120.0) * self.k
            hy = st.head_pitch - st.head_lift
            self.hair_hist.append((hx, hy))
            lag = int(p["hair_lag_frames"])
            if len(self.hair_hist) > lag + 1:
                self.hair_hist.pop(0)
            ox, oy = self.hair_hist[0]
            g = p["hair_gain"]
            st.hair_lag = (g * (ox - hx), g * (oy - hy))

        # ---- variant switch / cross-fade
        while self.pending_variant and self.pending_variant[0][0] <= n:
            s, to, frames = self.pending_variant.pop(0)
            cur = self.fade[1] if self.fade else self.variant
            if self.fade:  # a switch during a fade: finish the old fade at once (no frozen or jumping frame)
                self.variant = self.fade[1]
                self.fade = None
            if to != cur:
                if frames <= 0:
                    self.variant = to
                else:
                    self.fade = (cur, to, n, frames)
        if self.fade:
            a, b, s, frames = self.fade
            u = (n - s + 1) / frames
            if u >= 1.0:
                self.variant, self.fade = b, None
                st.variant = b
            else:
                st.variant, st.variant_to, st.variant_mix = a, b, smoothstep(u)
        else:
            st.variant = self.variant

        self.n += 1
        return st
