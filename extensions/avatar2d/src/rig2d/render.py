"""Renderer: turns a FrameState into one RGBA frame using only a Pack's data (DESIGN.md sections 2-3).

Per frame: the variant's opaque base (base image over its background colour) is copied to a canvas, the chosen
sprites are alpha-composited in their rects (eyes with iris, brows, mouth, overlays), optionally two such canvases are
cross-faded for a variant change, and the result is mesh-warped once (head roll/pitch/yaw/lift, breath, shift, hair
lag, deformers) into the output buffer with a single cv2.remap.

Everything that does not depend on the frame is precomputed once per pack and shared by every Renderer of that pack
(`Pack.cached`): premultiplied sprites cropped to their alpha bounding box, iris images pre-shifted to quarter-pixel
phases, the default iris clips, the opaque bases, and the warp basis fields on a coarse grid. A frame then costs a
1 MB copy, a few small uint8 composites, one tiny matrix product, one cv2.resize and one cv2.remap.

Warp grid: the displacement is evaluated on nodes every G = 7 px starting at pixel 0 and bilinearly upsampled with
cv2.resize. For an odd spacing G, cv2.resize's pixel-centre convention puts node i exactly on pixel (G-1)/2 + G*i of
the resized buffer, so a view offset by (G-1)/2 is pixel-aligned: pixel 0 sits exactly on node 0 (where the edge pin
is 0), and because the map stores absolute source coordinates the identity part is reproduced exactly. When W-1 or
H-1 is not a multiple of G the last column/row lies between nodes, so it is reset to identity after the upsample to
keep the outermost pixels pinned exactly. Deformers are small (radius ~ a mouth corner), so they are added at full
resolution into their own little window instead of being blurred by the coarse grid.

A Renderer holds per-session scratch buffers and is not thread-safe: use one per session/thread.
"""
from __future__ import annotations

import math
import operator
from typing import Any

import cv2
import numpy as np

from rig2d.pack import Pack, mask_from_rgba
from rig2d.state import FrameState

G = 7                 # coarse warp grid spacing in pixels (odd, see the module docstring)
IRIS_PHASES = 4       # iris placement resolution: 1/4 px
OPEN_BELOW = 0.3      # FrameState.eyes below this -> the open-like state
HALF_BELOW = 0.75     # below this -> "half", else "closed"
_COEFS = ("roll", "pitch", "yaw", "breath", "shift_x", "shift_y", "hair_x", "hair_y")


class _Sprite:
    """A premultiplied RGBA sprite cropped to its alpha bounding box, ready for uint8 'over' compositing:
    dst = pm + dst * inv / 255, with inv = 255 - alpha on all four channels (so the opaque canvas stays alpha 255)."""
    __slots__ = ("x", "y", "pm", "inv")

    def __init__(self, x: int, y: int, pm: np.ndarray, inv: np.ndarray):
        self.x, self.y, self.pm, self.inv = x, y, pm, inv


def _make_sprite(rgba: np.ndarray, x: int, y: int) -> _Sprite | None:
    """Sprite for `rgba` placed with its top-left at canvas (x, y); None when fully transparent."""
    alpha = rgba[..., 3]
    ys, xs = np.nonzero(alpha)
    if len(xs) == 0:
        return None
    y0, y1, x0, x1 = ys.min(), ys.max() + 1, xs.min(), xs.max() + 1
    crop = rgba[y0:y1, x0:x1]
    a = crop[..., 3:4].astype(np.uint16)
    pm = np.empty(crop.shape, np.uint8)
    pm[..., :3] = (crop[..., :3] * a + 127) // 255
    pm[..., 3] = crop[..., 3]
    inv = np.ascontiguousarray(np.repeat(255 - crop[..., 3:4], 4, axis=2))
    return _Sprite(x + int(x0), y + int(y0), _frozen(pm), _frozen(inv))


def _frozen(a: np.ndarray) -> np.ndarray:
    """Marks shared compiled data read-only: it is used by every Renderer of the pack, possibly on many threads."""
    a.flags.writeable = False
    return a


class _Iris:
    """Iris of one eye part: pre-shifted premultiplied images, range, and per eye state the clip, the centres the
    iris is drawn at and the over sprite."""
    __slots__ = ("phases", "half", "range", "clips", "shown", "overs")

    def __init__(self, rgba: np.ndarray, rng: list, clips: dict, shown: dict, overs: dict):
        # Crop to the drawn pixels (transparent margins cost time and memory in every phase), remembering where the
        # image centre ((w-1)/2, (h-1)/2), which is what gets placed on an iris centre, lies in the crop.
        ys, xs = np.nonzero(rgba[..., 3])
        if len(xs) == 0:
            self.phases, self.half = None, (0.0, 0.0)  # fully transparent: nothing to draw (overs still are)
        else:
            y0, x0 = int(ys.min()), int(xs.min())
            crop = rgba[y0:ys.max() + 1, x0:xs.max() + 1]
            h, w = crop.shape[:2]
            self.half = ((rgba.shape[1] - 1) / 2.0 - x0, (rgba.shape[0] - 1) / 2.0 - y0)
            prem = crop.astype(np.float32)
            prem[..., :3] *= prem[..., 3:4] / 255.0
            pad = cv2.copyMakeBorder(prem, 1, 1, 1, 1, cv2.BORDER_CONSTANT, value=0)
            # phases[py][px] = the padded iris shifted right/down by (px, py) / IRIS_PHASES pixels
            self.phases = [[_frozen(cv2.warpAffine(pad, np.float32([[1, 0, px / IRIS_PHASES],
                                                                     [0, 1, py / IRIS_PHASES]]),
                                                   (w + 2, h + 2), flags=cv2.INTER_LINEAR,
                                                   borderMode=cv2.BORDER_CONSTANT))
                            for px in range(IRIS_PHASES)] for py in range(IRIS_PHASES)]
        self.range = tuple(rng)
        self.clips = clips      # {eye state: float32 (h, w) 0..1 of the eye rect}; the iris shows in these states only
        self.shown = shown      # {eye state: [(cx, cy), ...]}: the centres the iris is drawn at in that state
        self.overs = overs      # {eye state: _Sprite | None} drawn over the iris


def _iris_states(pack: Pack, part: dict) -> tuple[dict, dict]:
    """({state: clip}, {state: centres}) for the open-like states of an eye part that show the iris.

    A state with an explicit clip or over shows the iris at every centre (the artist prepared it for the iris). Any
    other open-like state uses its sprite's alpha as the clip and shows the iris at the centres that alpha covers
    (>= 50% at the centre pixel): an extra open state such as "wide" gets its iris automatically, a smile-style arc
    (transparent at the centre) gets none, and a wink-style state gets it on the open eye only. "half" and "closed"
    never show it (pack.py rejects a clip/over for them; the resting iris is painted into those sprites)."""
    spec = part["iris"]
    x, y, w, h = part["rect"]
    clips, shown = {}, {}
    for state, path in part["states"].items():
        if state in ("half", "closed"):
            continue
        explicit = state in spec["clip"] or state in spec["over"]
        clip_src = spec["clip"].get(state)
        clip = mask_from_rgba(pack.image(clip_src)) if clip_src else pack.image(path)[..., 3]
        centers = [(cx, cy) for cx, cy in spec["centers"]
                   if explicit or clip[min(round(cy) - y, h - 1), min(round(cx) - x, w - 1)] >= 128]
        if centers:
            clips[state] = _frozen(clip.astype(np.float32) / 255.0)
            shown[state] = centers
    return clips, shown


class _EyePart:
    __slots__ = ("rect", "states", "iris")

    def __init__(self, rect: list, states: dict, iris: _Iris | None):
        self.rect, self.states, self.iris = rect, states, iris


class _Variant:
    """One variant's compiled art: opaque base and sprites (shared with other variants when the file is the same)."""
    __slots__ = ("base", "eyes", "mouth", "brows", "overlays")

    def __init__(self, base, eyes, mouth, brows, overlays):
        self.base, self.eyes, self.mouth, self.brows, self.overlays = base, eyes, mouth, brows, overlays


def _compile_variants(pack: Pack) -> list[_Variant]:
    """Every variant's opaque base and compiled sprites (built once per pack, see Pack.cached)."""
    sprites: dict[tuple, _Sprite | None] = {}
    irises: dict[tuple, _Iris] = {}

    def sprite(path: str, rect: list) -> _Sprite | None:
        key = (path, rect[0], rect[1])
        if key not in sprites:
            sprites[key] = _make_sprite(pack.image(path), rect[0], rect[1])
        return sprites[key]

    out = []
    w, h = pack.size
    for vi, variant in enumerate(pack.spec["variants"]):
        parts = pack.variant_parts(vi)
        base_img = pack.image(variant["base"])
        bg = np.empty((h, w, 4), np.uint8)
        bg[...] = (*variant["background"], 255)
        base = _make_sprite(base_img, 0, 0)
        if base is not None:
            roi = bg[base.y:base.y + base.pm.shape[0], base.x:base.x + base.pm.shape[1]]
            cv2.add(cv2.multiply(roi, base.inv, scale=1 / 255.0), base.pm, dst=roi)
        eyes = []
        for part in parts["eyes"]:
            rect = part["rect"]
            states = {name: sprite(p, rect) for name, p in part["states"].items()}
            iris = None
            if part["iris"]:
                spec = part["iris"]
                # Variants that change none of the iris inputs share one compiled iris.
                key = (spec["image"], tuple(sorted(spec["clip"].items())), tuple(sorted(spec["over"].items())),
                       tuple(sorted(part["states"].items())), tuple(rect), tuple(map(tuple, spec["centers"])),
                       tuple(spec["range"]))
                if key not in irises:
                    clips, shown = _iris_states(pack, part)
                    overs = {s: sprite(p, rect) for s, p in spec["over"].items()}
                    irises[key] = _Iris(pack.image(spec["image"]), spec["range"], clips, shown, overs)
                iris = irises[key]
            eyes.append(_EyePart(rect, states, iris))
        mouth = {name: sprite(p, parts["mouth"]["rect"]) for name, p in parts["mouth"]["shapes"].items()}
        brows = ({name: sprite(p, parts["brows"]["rect"]) for name, p in parts["brows"]["states"].items()}
                 if parts["brows"] else {})
        overlays = [(name, sprite(o["image"], o["rect"])) for name, o in parts["overlays"].items()]
        out.append(_Variant(_frozen(bg), eyes, mouth, brows, overlays))
    return out


def region_weight(region: dict, xs: np.ndarray, ys: np.ndarray, pack: Pack) -> np.ndarray:
    """Weight field of a rig region at points (xs, ys): 1 inside, smoothstep falloff to 0 over `feather` px.
    (Also used by the importer's preview to tint the regions.)"""
    if "mask" in region:
        m = mask_from_rgba(pack.image(region["mask"])).astype(np.float32) / 255.0
        m = cv2.blur(m, (G, G))  # area-average so sampling every G px does not alias hard mask edges
        h, w = m.shape
        return m[np.clip(ys.astype(int), 0, h - 1), np.clip(xs.astype(int), 0, w - 1)]
    feather = region["feather"]
    if "ellipse" in region:
        cx, cy, rx, ry = region["ellipse"]
        dx, dy = xs - cx, ys - cy
        r = np.sqrt((dx / rx) ** 2 + (dy / ry) ** 2)
        # distance outside the ellipse measured along the ray from its centre (exact for circles)
        dist = np.where(r > 1.0, np.hypot(dx, dy) * (1.0 - 1.0 / np.maximum(r, 1e-9)), 0.0)
    else:
        x, y, w, h = region["rect"]
        dist = np.hypot(np.maximum(np.maximum(x - xs, xs - (x + w)), 0.0),
                        np.maximum(np.maximum(y - ys, ys - (y + h)), 0.0))
    if feather <= 0:
        return (dist <= 0).astype(np.float64)
    return 1.0 - _smoothstep(dist / feather)


def _smoothstep(t: np.ndarray) -> np.ndarray:
    t = np.clip(t, 0.0, 1.0)
    return t * t * (3.0 - 2.0 * t)


class _Warp:
    """Variant-independent warp data: coarse node grid, basis fields (one per motion coefficient), deformer windows."""

    def __init__(self, pack: Pack):
        w, h = pack.size
        rig = pack.rig
        self.nx, self.ny = (w - 1 + G - 1) // G + 1, (h - 1 + G - 1) // G + 1
        edges = pack.rig.get("pin_edges", (True, True, True, True))
        # last column / row between grid nodes: reset to identity after the upsample, where that edge is pinned
        self.fix_right = edges[2] and (w - 1) % G != 0
        self.fix_bottom = edges[3] and (h - 1) % G != 0
        self.ring_fix = self.fix_right or self.fix_bottom
        ys, xs = np.mgrid[0:self.ny, 0:self.nx].astype(np.float64) * G
        self.ident = _frozen(np.ascontiguousarray(np.dstack([xs, ys]).astype(np.float32)))
        edges = rig.get("pin_edges", (True, True, True, True))
        pin = self._pin(xs, ys, w, h, rig["pin_margin"], edges)
        regions = rig["regions"]
        w_head = region_weight(regions["head"], xs, ys, pack) * pin
        w_face = region_weight(regions["face"], xs, ys, pack) * pin
        w_hb = np.maximum(w_head, region_weight(regions["body"], xs, ys, pack) * pin)
        w_hair = region_weight(regions["hair"], xs, ys, pack) * pin if "hair" in regions else np.zeros_like(xs)
        nkx, nky = rig["neck"]
        ground = rig["breath"].get("ground", h)
        profile = np.clip((ground - ys) / max(ground - nky, 1.0), 0.0, 1.0)
        zero = np.zeros_like(xs)
        fields = {  # (D_x, D_y) per unit coefficient, see DESIGN.md section 2
            "roll": (-(ys - nky) * w_head, (xs - nkx) * w_head),
            "pitch": (zero, w_head),
            "yaw": (rig["head"]["turn_px"] * w_head + rig["head"]["face_turn_px"] * w_face, zero),
            "breath": (zero, rig["breath"]["amp_px"] * profile * w_hb),
            "shift_x": (w_hb, zero), "shift_y": (zero, w_hb),
            "hair_x": (w_hair, zero), "hair_y": (zero, w_hair),
        }
        self.basis = _frozen(np.stack([np.dstack(fields[k]).astype(np.float32).ravel() for k in _COEFS]))
        self.deformers = {}
        for name, points in rig["deformers"].items():
            windows = (self._deformer_window(p, w, h, rig["pin_margin"], edges) for p in points)
            self.deformers[name] = [win for win in windows if win is not None]

    @staticmethod
    def _pin(xs: np.ndarray, ys: np.ndarray, w: int, h: int, margin: float,
             edges=(True, True, True, True)) -> np.ndarray:
        """1 inside, 0 at the outermost pixels of the pinned edges ([left, top, right, bottom]): smoothstep of the
        distance to the nearest pinned edge pixel / margin. An unpinned edge (a crop through the picture) moves
        freely; the remap samples past it as the edge row/column replicated."""
        far = np.full(np.shape(xs), np.inf)
        d = far
        for pinned, dist in zip(edges, (xs, ys, w - 1 - xs, h - 1 - ys)):
            if pinned:
                d = np.minimum(d, dist)
        return _smoothstep(d / margin)

    @classmethod
    def _deformer_window(cls, point: dict, w: int, h: int, margin: float, edges=(True, True, True, True)):
        """(y0, y1, x0, x1, D field (h, w, 2) float32) of one deformer point at full resolution, or None if it
        lies entirely outside the canvas."""
        (ax, ay), r, (mx, my) = point["at"], point["radius"], point["move"]
        x0, x1 = max(0, math.floor(ax - r)), min(w, math.ceil(ax + r) + 1)
        y0, y1 = max(0, math.floor(ay - r)), min(h, math.ceil(ay + r) + 1)
        if x0 >= x1 or y0 >= y1:
            return None
        ys, xs = np.mgrid[y0:y1, x0:x1].astype(np.float64)
        q = ((xs - ax) ** 2 + (ys - ay) ** 2) / (r * r)
        bump = np.where(q < 1.0, (1.0 - q) ** 2, 0.0) * cls._pin(xs, ys, w, h, margin, edges)
        return y0, y1, x0, x1, _frozen(np.dstack([mx * bump, my * bump]).astype(np.float32))


def _finite(v: Any, lo: float, hi: float) -> float:
    """float(v) clamped to [lo, hi]; anything non-numeric or non-finite becomes 0 (FrameState fallbacks)."""
    try:
        f = float(v)
    except (TypeError, ValueError):
        return 0.0
    return min(max(f, lo), hi) if math.isfinite(f) else 0.0


def _pair(v: Any, limit: float) -> tuple[float, float]:
    try:
        a, b = v
    except (TypeError, ValueError):
        return 0.0, 0.0
    return _finite(a, -limit, limit), _finite(b, -limit, limit)


def _index(v: Any, n: int) -> int:
    """v as an index in [0, n), else -1. Any integer type counts (numpy integers too, via operator.index), but not
    bools or floats: a variant index is never meant as True or 1.0."""
    if isinstance(v, (bool, np.bool_)):
        return -1
    try:
        i = operator.index(v)
    except TypeError:
        return -1
    return i if 0 <= i < n else -1


class Renderer:
    """Draws FrameStates of one pack. `render()` returns a reused (H, W, 4) uint8 RGBA C-contiguous buffer with
    alpha 255 everywhere; copy it before keeping it past the next call. Not thread-safe (one per session)."""

    def __init__(self, pack: Pack):
        self.pack = pack
        self._variants: list[_Variant] = pack.cached("render.variants", _compile_variants)
        self._warp: _Warp = pack.cached("render.warp", _Warp)
        w, h = pack.size
        self._out = np.empty((h, w, 4), np.uint8)
        self._canvas = np.empty((h, w, 4), np.uint8)
        self._canvas_to = np.empty((h, w, 4), np.uint8)
        self._blend = np.empty((h, w, 4), np.uint8)
        self._tmp = np.empty((h, w, 4), np.uint8)       # scratch for composites (sliced to the sprite size)
        wp = self._warp
        self._big = np.empty((wp.ny * G, wp.nx * G, 2), np.float32)
        o = (G - 1) // 2
        self._map = self._big[o:o + h, o:o + w]          # pixel-aligned view (see module docstring)
        self._coarse = np.empty_like(wp.ident)
        self._dflat = np.empty(wp.basis.shape[1], np.float32)
        self._coef = np.zeros(len(_COEFS), np.float32)
        self._edge_x = np.arange(w, dtype=np.float32)
        self._edge_y = np.arange(h, dtype=np.float32)
        self._limit = float(max(w, h))

    # ------------------------------------------------------------------------------------------------- public API

    def render(self, state: FrameState) -> np.ndarray:
        """Renders `state` into the reused output buffer and returns it."""
        self._render_into(state, self._out)
        return self._out

    def rest_frame(self, variant: int = 0) -> np.ndarray:
        """Neutral pose of `variant` (eyes open, mouth X, no motion) as a new array (e.g. for the poster)."""
        out = np.empty_like(self._out)
        self._render_into(FrameState(variant=variant), out)
        return out

    # -------------------------------------------------------------------------------------------------- internals

    def _render_into(self, s: FrameState, out: np.ndarray) -> None:
        pack = self.pack
        n = len(self._variants)
        v = max(_index(s.variant, n), 0)
        vt = _index(s.variant_to, n)
        mix = _finite(s.variant_mix, 0.0, 1.0)
        if vt >= 0 and mix >= 1.0:
            v, vt = vt, -1
        elif vt == v or mix <= 0.0:
            vt = -1

        closure = _finite(s.eyes, -1.0, 2.0)
        if closure < OPEN_BELOW:
            eye_state = s.eye_open_state if isinstance(s.eye_open_state, str) and s.eye_open_state in \
                pack.eye_states else "open"
        else:
            eye_state = "half" if closure < HALF_BELOW else "closed"
        mouth = s.mouth if isinstance(s.mouth, str) and s.mouth in pack.mouth_shapes else "X"
        brows = s.brows if isinstance(s.brows, str) else None
        if brows == "":
            brows = "neutral"
        if brows not in pack.brow_states:
            brows = None
        overlays = {}
        if isinstance(s.overlays, dict):
            for name, a in s.overlays.items():
                if isinstance(name, str) and name in pack.overlay_names:
                    a = _finite(a, 0.0, 1.0)
                    if a > 0.5 / 255.0:
                        overlays[name] = a
        gaze = _pair(s.gaze, 1.0)
        args = (eye_state, gaze, mouth, brows, overlays)

        self._compose(self._canvas, self._variants[v], *args)
        src = self._canvas
        if vt >= 0:
            self._compose(self._canvas_to, self._variants[vt], *args)
            cv2.addWeighted(self._canvas, 1.0 - mix, self._canvas_to, mix, 0.0, dst=self._blend)
            src = self._blend
        self._warp_into(src, out, s)

    def _compose(self, dst: np.ndarray, var: _Variant, eye_state: str, gaze: tuple[float, float], mouth: str,
                 brows: str | None, overlays: dict[str, float]) -> None:
        """Pre-warp canvas: base, then eyes (state sprite, iris, over), brows, mouth, overlays (DESIGN order)."""
        np.copyto(dst, var.base)
        for eye in var.eyes:
            self._blit(dst, eye.states[eye_state])
            iris = eye.iris
            if iris is not None and eye_state in iris.clips:
                self._draw_iris(dst, eye, iris, eye_state, gaze)
                self._blit(dst, iris.overs.get(eye_state))
        if brows is not None:
            self._blit(dst, var.brows[brows])
        self._blit(dst, var.mouth[mouth])
        for name, spr in var.overlays:
            if name in overlays:
                self._blit(dst, spr, overlays[name])

    def _blit(self, dst: np.ndarray, spr: _Sprite | None, alpha: float = 1.0) -> None:
        """dst = spr over dst (premultiplied, uint8); with alpha < 1 the result is faded back toward dst."""
        if spr is None:
            return
        h, w = spr.pm.shape[:2]
        roi = dst[spr.y:spr.y + h, spr.x:spr.x + w]
        tmp = self._tmp[:h, :w]
        cv2.multiply(roi, spr.inv, dst=tmp, scale=1.0 / 255.0)
        if alpha >= 1.0:
            cv2.add(tmp, spr.pm, dst=roi)
        else:
            cv2.add(tmp, spr.pm, dst=tmp)
            cv2.addWeighted(roi, 1.0 - alpha, tmp, alpha, 0.0, dst=roi)

    @staticmethod
    def _draw_iris(dst: np.ndarray, eye: _EyePart, iris: _Iris, state: str, gaze: tuple[float, float]) -> None:
        """Draws the iris at each of the state's centres + gaze * range, clipped to the state's clip mask."""
        if iris.phases is None:
            return
        rx, ry, rw, rh = eye.rect
        clip = iris.clips[state]
        for cx, cy in iris.shown[state]:
            qx = round((cx + gaze[0] * iris.range[0] - iris.half[0]) * IRIS_PHASES)
            qy = round((cy + gaze[1] * iris.range[1] - iris.half[1]) * IRIS_PHASES)
            ix, px = divmod(qx, IRIS_PHASES)
            iy, py = divmod(qy, IRIS_PHASES)
            img = iris.phases[py][px]
            ph, pw = img.shape[:2]
            x0, y0 = ix - 1, iy - 1                       # padded image's top-left on the canvas
            cx0, cy0 = max(x0, rx), max(y0, ry)
            cx1, cy1 = min(x0 + pw, rx + rw), min(y0 + ph, ry + rh)
            if cx0 >= cx1 or cy0 >= cy1:
                continue
            lay = img[cy0 - y0:cy1 - y0, cx0 - x0:cx1 - x0] * clip[cy0 - ry:cy1 - ry, cx0 - rx:cx1 - rx, None]
            sub = dst[cy0:cy1, cx0:cx1]
            res = lay + sub * (1.0 - lay[..., 3:4] * (1.0 / 255.0)) + 0.5
            np.copyto(sub, res, casting="unsafe")

    def _warp_into(self, src: np.ndarray, out: np.ndarray, s: FrameState) -> None:
        """out(x) = src(x - D(x)) with D from the motion channels (DESIGN.md section 2)."""
        wp, c, lim = self._warp, self._coef, self._limit
        c[0] = math.radians(_finite(s.head_roll, -90.0, 90.0))
        c[1] = _finite(s.head_pitch, -lim, lim) - _finite(s.head_lift, -lim, lim)
        c[2] = _finite(s.head_yaw, -4.0, 4.0)
        c[3] = -_finite(s.breath, -4.0, 4.0)
        c[4], c[5] = _pair(s.shift, lim)
        c[6], c[7] = _pair(s.hair_lag, lim)
        deform = []
        if isinstance(s.deform, dict):
            for name, weight in s.deform.items():
                if isinstance(name, str) and name in wp.deformers:
                    weight = _finite(weight, -4.0, 4.0)
                    if weight != 0.0:
                        deform.append((wp.deformers[name], weight))
        if not c.any() and not deform:
            np.copyto(out, src)  # rest pose: no resampling at all
            return
        np.matmul(c, wp.basis, out=self._dflat)
        np.subtract(wp.ident.reshape(-1), self._dflat, out=self._coarse.reshape(-1))
        cv2.resize(self._coarse, (self._big.shape[1], self._big.shape[0]), dst=self._big,
                   interpolation=cv2.INTER_LINEAR)
        m = self._map
        for windows, weight in deform:
            for y0, y1, x0, x1, field in windows:
                m[y0:y1, x0:x1] -= weight * field
        if wp.ring_fix:
            h, w = m.shape[:2]
            if wp.fix_right:
                m[:, w - 1, 0], m[:, w - 1, 1] = w - 1, self._edge_y
            if wp.fix_bottom:
                m[h - 1, :, 0], m[h - 1, :, 1] = self._edge_x, h - 1
        cv2.remap(src, m, None, cv2.INTER_LINEAR, dst=out, borderMode=cv2.BORDER_REPLICATE)
