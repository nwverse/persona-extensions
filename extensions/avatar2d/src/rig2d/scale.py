"""Scaled working copies of a pack (docs/EXTENSION.md section 4).

    from rig2d.scale import scaled_pack
    small = scaled_pack(pack, 720, cache_dir)   # a normal rig2d.pack.Pack; Renderer(small) works unchanged

`scaled_pack(pack, side, cache_dir)` returns a pack whose larger canvas side is `min(side, max(W, H))`: the pack
itself when no scaling is needed (it never upscales), otherwise a copy built once and cached on disk under
`cache_dir/<pack.sha256[:16]>-<side>/`. The copy is written to a temporary sibling directory, validated with
`load_pack`, then renamed into place; a later call (in this or another process) reuses it when it is present, intact
(it has a SHA256SUMS file and every listed hash matches) and was built from the same source pack by the same scaler
version; otherwise it is rebuilt and replaces the old copy. Within one process the loaded copy is also memoised
(weakly: while anyone still uses it), so every session of the engine shares one Pack object and therefore one set of
compiled render data (see Pack.cached).

Concurrency. Checking, building and replacing one entry happen under an exclusive per-entry lock: a thread lock within
the process plus an flock on `cache_dir/.lock-<sha16>-<side>` across processes (the engine's worker processes and
spares start together and ask for the same copies, e.g. all rebuilding after a SCALER_VERSION bump). So one process
builds, the others wait for it and then reuse its copy, and nobody moves or deletes a copy another process is reading.
`prune` takes the same lock before it removes an entry. A loaded Pack holds its images in memory, so replacing or
pruning a directory never breaks a Pack that is already in use.

What gets scaled. Everything the renderer interprets in canvas pixels, i.e. the whole resolved `parts` and `rig`:
canvas size; every part rect (eyes, mouth, brows, overlays); every image (bases, sprites, iris images, iris clips and
overs, region masks, including every variant override); iris centres and range; region ellipses, rects and feathers;
the neck pivot; pin_margin; head turn_px / face_turn_px; breath amp_px; deformer at / radius / move. The rig is written
fully resolved (face, body, neck and every size-dependent default made explicit), so nothing is re-derived from
rounded values at the new size. Ids, labels, colours, expressions and idle are copied unchanged: they are animator
data, and any pixel amounts the animator produces (FrameState.head_pitch, head_lift, shift, hair_lag, built-in or
from the pack) are converted in one place with `scale_state`, so they can never be scaled twice or only in part.

Geometry. Let sx = W2 / W and sy = H2 / H (both exact ratios; the smaller side is rounded to an even number, so they
differ by at most a fraction of a pixel over the canvas). Two coordinate kinds appear in a pack:
- Pixel edges (rects): a rect [x, y, w, h] covers the pixel squares x .. x + w. Its scaled edges are x * sx and
  (x + w) * sx, rounded OUTWARD (floor / ceil), so a partially covered border pixel is kept rather than cut off, and
  the scaled sprite is exactly the scaled rect's size (it is the area average of the original sprite over exactly
  those new pixels, so it sits on the canvas with sub-pixel accuracy despite the integer rect).
- Pixel-index points (iris centres, neck, deformer positions, region ellipses/rects): the renderer evaluates these at
  pixel indices (pixel i's centre is i), and a resize maps index i to (i + 0.5) * s - 0.5 (OpenCV's convention, the
  same one cv2.resize uses), so points use that map and lengths scale by s. Isotropic lengths (feathers, deformer
  radius, pin_margin) scale by sqrt(sx * sy).

Images. Every image is resized with cv2.INTER_AREA (exact area averaging). RGBA images are resized PREMULTIPLIED
(colour x alpha in float32, then divided back), because the colour of transparent pixels is arbitrary in a pack
(PACK_FORMAT.md section 5) and must not bleed into the edges. Rect-placed images (sprites, clips, overs, bases) are
resampled inside a window of the original canvas aligned to the scale ratio's period, i.e. exactly what one
cv2.resize of the whole canvas would produce there, so neighbouring layers line up with each other and with the base.
Region masks are reduced to their luma x alpha value first and stored as grayscale PNGs. Iris images may be any size
and are placed by their centre, so they are simply resized to round(w * sx) x round(h * sy) (cv2.resize maps centre
to centre exactly).

Other helpers: `scaled_size` (the size a side gives), `scale_state` (FrameState pixel channels into a scaled pack's
pixels), `pixel_scale` (sx, sy between two packs) and `prune` (drop cached copies of packs no longer in use).
"""
from __future__ import annotations

import contextlib
import copy
import hashlib
import json
import math
import os
import re
import shutil
import threading
import time
import uuid
import weakref
from typing import Any, Iterable, Iterator

import cv2
import numpy as np

from rig2d.pack import SUMS_FILE, Pack, PackError, dump_json, load_pack, mask_from_rgba, sha256_listing
from rig2d.state import FrameState

try:
    import fcntl
except ImportError:  # pragma: no cover - not on the supported platforms (macOS, Linux)
    fcntl = None  # type: ignore[assignment]

SCALER_VERSION = 2      # bump when the output of the scaler changes: cached copies of an older version are rebuilt
MIN_SIDE = 64           # load_pack's smallest canvas side
PNG_LEVEL = 3           # zlib level for cached PNGs: the cache is rebuildable, so favour build speed over bytes
STALE_TMP_S = 3600      # temporary build directories older than this are left over from a crash: removed
META_KEY = "_scaled"    # pack.json key recording what a copy was built from (keys with "_" are ignored by load_pack)
# cache entry directory names: "<sha16>-<side>" (scaled_pack) and "<sha16>-v<x>-<y>-<w>-<h>-<W>x<H>" (view_pack)
_KEY = r"[0-9]+|v[0-9]+-[0-9]+-[0-9]+-[0-9]+-[0-9]+x[0-9]+"
_ENTRY_RE = re.compile(r"^([0-9a-f]{16})-(" + _KEY + r")$")
_LOCK_RE = re.compile(r"^\.lock-(([0-9a-f]{16})-(?:" + _KEY + r"))$")      # per-entry lock files (empty)
_TEMP_RE = re.compile(r"^\.(tmp|old)-[0-9a-f]{16}-(?:" + _KEY + r")-.+$")   # build / replace scratch directory names

# (source sha256, side, cache dir) -> the loaded copy, for as long as anyone (a session, the service's pack cache)
# still uses it: every user shares one Pack and its compiled render data, and nothing is kept alive just by the memo.
_MEMO: "weakref.WeakValueDictionary[tuple, Pack]" = weakref.WeakValueDictionary()
_MEMO_LOCK = threading.Lock()
_BUILD_LOCKS: dict[tuple, threading.Lock] = {}      # one build at a time per key within this process (see also
                                                    # _entry_lock, the same across processes)


# ------------------------------------------------------------------------------------------------------ public API

def scaled_size(size: tuple[int, int], side: int) -> tuple[int, int]:
    """The canvas size of a copy of a `size` (W, H) canvas whose larger side is min(side, max(W, H)).

    Returns `size` unchanged when no scaling is needed. The smaller side keeps the aspect ratio, rounded to an even
    number (video encoders need even sizes). Raises ValueError for a side that is not an even integer >= 64, or when
    the smaller side would end up below 64 px (an extremely elongated canvas: render it unscaled instead)."""
    if isinstance(side, bool) or not isinstance(side, int) or side < MIN_SIDE or side % 2:
        raise ValueError(f"side must be an even integer >= {MIN_SIDE}, got {side!r}")
    w, h = int(size[0]), int(size[1])
    big = max(w, h)
    if side >= big:
        return w, h
    s = side / big
    w2, h2 = (side, 2 * round(h * s / 2)) if w >= h else (2 * round(w * s / 2), side)
    if min(w2, h2) < MIN_SIDE:
        raise ValueError(f"a {w}x{h} canvas scaled to {side} would be {w2}x{h2}, below the {MIN_SIDE} px minimum")
    return w2, h2


def scaled_pack(pack: Pack, side: int, cache_dir: str) -> Pack:
    """A copy of `pack` whose larger side is min(side, max(W, H)) (see the module docstring); `pack` itself when no
    scaling is needed. Built once into cache_dir/<sha256[:16]>-<side>/ and reused from there and from memory; while
    one caller (thread or process) builds or replaces that entry, the others wait for it and then reuse its copy.

    Raises ValueError for an unusable side (see scaled_size), OSError when the cache cannot be written, and PackError
    if the scaled copy does not validate (a bug: the caller can fall back to the original pack)."""
    w2, h2 = scaled_size(pack.size, side)
    if (w2, h2) == tuple(pack.size):
        return pack
    return _cached(pack, [0, 0, pack.size[0], pack.size[1]], (w2, h2), str(side), side, cache_dir)


def view_pack(pack: Pack, frame: list[int], size: tuple[int, int], cache_dir: str) -> Pack:
    """A working copy showing only `frame` ([x, y, w, h] integer canvas pixels inside the canvas) of `pack`, scaled
    to exactly `size` (W2, H2) (down or up; the axes may differ by a fraction of a pixel when the frame's aspect is
    not exactly W2 / H2). `pack` itself when the frame is the whole canvas at its own size. Same caching as
    scaled_pack, in cache_dir/<sha256[:16]>-v<x>-<y>-<w>-<h>-<W2>x<H2>/.

    Parts that reach past the frame are clipped to it (a part entirely outside becomes a transparent 1x1 sprite on
    the edge). Only the frame edges that are edges of the canvas stay pinned (rig.pin_edges); the breath ground line,
    the neck, regions and deformers keep their canvas positions, so the copy moves like the same part of the whole
    canvas. Raises ValueError for a frame outside the canvas or a size below 64 px or odd."""
    x, y, w, h = (int(v) for v in frame)
    if w < 1 or h < 1 or x < 0 or y < 0 or x + w > pack.size[0] or y + h > pack.size[1]:
        raise ValueError(f"frame {frame} is not inside the {pack.size[0]}x{pack.size[1]} canvas")
    w2, h2 = (int(v) for v in size)
    if min(w2, h2) < MIN_SIDE or w2 % 2 or h2 % 2:
        raise ValueError(f"view size must be even and at least {MIN_SIDE}: {size}")
    if [x, y, w, h] == [0, 0, pack.size[0], pack.size[1]] and (w2, h2) == tuple(pack.size):
        return pack
    return _cached(pack, [x, y, w, h], (w2, h2), f"v{x}-{y}-{w}-{h}-{w2}x{h2}", None, cache_dir)


def _cached(pack: Pack, frame: list[int], size: tuple[int, int], tag: str, side: int | None, cache_dir: str) -> Pack:
    w2, h2 = size
    cache_dir = os.path.abspath(os.fspath(cache_dir))
    key = (pack.sha256, tag, cache_dir)
    with _MEMO_LOCK:
        result = _MEMO.get(key)
        if result is not None:
            return result
        lock = _BUILD_LOCKS.setdefault(key, threading.Lock())
    with lock:  # a second session asking for the same copy waits for the first build instead of repeating it
        with _MEMO_LOCK:
            result = _MEMO.get(key)
            if result is not None:
                return result
        name = f"{pack.sha256[:16]}-{tag}"
        final = os.path.join(cache_dir, name)
        meta = _meta(pack, side, (w2, h2), frame)
        os.makedirs(cache_dir, exist_ok=True)
        # Across processes: check, build and replace under the entry's flock, so a process never moves aside or
        # deletes a copy another one is building or reading, and one that waited for a build reuses its result.
        with _entry_lock(cache_dir, name):
            result = _load_cached(final, meta)
            if result is None:
                result = _build(pack, frame, (w2, h2), cache_dir, final, meta, tag)
        with _MEMO_LOCK:
            _MEMO[key] = result
        return result


def pixel_scale(original: Pack, scaled: Pack) -> tuple[float, float]:
    """(sx, sy): how many pixels of `scaled` one pixel of `original` is, per axis (1.0 for the same pack)."""
    return scaled.size[0] / original.size[0], scaled.size[1] / original.size[1]


def scale_state(state: FrameState, sx: float, sy: float | None = None) -> FrameState:
    """A copy of `state` with its pixel channels (head_pitch, head_lift: y; shift, hair_lag: x, y) multiplied by
    (sx, sy), so a FrameState made for the original pack draws the same picture on a scaled copy. Everything else is
    resolution-independent (degrees, -1..1 amounts scaled by the pack's own rig, names, weights) and is kept.

    A value is converted exactly when the renderer would read it as a number (render._finite: float(v), finite), so
    NumPy scalars, bools and numeric strings are scaled too and come back as plain floats; anything the renderer
    treats as 0 (not convertible, NaN, inf) is kept as it is. Pairs are handled per component, like render._pair."""
    sy = sx if sy is None else sy
    s = state.copy()
    s.head_pitch = _mul(state.head_pitch, sy)
    s.head_lift = _mul(state.head_lift, sy)
    s.shift = _mul2(state.shift, sx, sy)
    s.hair_lag = _mul2(state.hair_lag, sx, sy)
    return s


def prune(cache_dir: str, keep: Iterable[str]) -> list[str]:
    """Removes cached copies built from packs that are not in `keep` (pack sha256 values, full or the first 16 hex
    digits), their lock files, and scratch directories left over from crashed builds. Returns the removed entry and
    scratch directory names (lock files are not listed). Only names this module creates are ever touched. Each entry
    is removed under its lock, so a build of it running in another process finishes first (and is then removed)."""
    keep16 = {k[:16] for k in keep}
    removed = []
    try:
        names = os.listdir(cache_dir)
    except FileNotFoundError:
        return removed
    now = time.time()
    drop: set[str] = set()   # entry names "<sha16>-<side>" to remove, found as a directory, a lock file or both
    for name in names:
        m, lk = _ENTRY_RE.match(name), _LOCK_RE.match(name)
        if m and m.group(1) not in keep16:
            drop.add(name)
        elif lk and lk.group(2) not in keep16:
            drop.add(lk.group(1))
        elif _TEMP_RE.match(name):
            path = os.path.join(cache_dir, name)
            if _age(path, now) > STALE_TMP_S:
                _remove(path)
                removed.append(name)
    for name in sorted(drop):
        path = os.path.join(cache_dir, name)
        with _entry_lock(cache_dir, name) as lock_path:
            if os.path.lexists(path):
                _remove(path)
                removed.append(name)
            if lock_path:   # unlinked while held: a waiter that locked this file notices and locks the new one
                _remove(lock_path)
    with _MEMO_LOCK:
        for key in [k for k in list(_MEMO.keys()) if k[0][:16] not in keep16 and k[2] == os.path.abspath(cache_dir)]:
            _MEMO.pop(key, None)
    return removed


# --------------------------------------------------------------------------------------------------------- geometry

class _Axis:
    """One axis of the scaling: the n original pixels from `off` on become m new pixels, the ratio exactly m / n
    (a scaled copy: off 0 and n the canvas side; a view: the frame's offset and length on this axis).

    `q` original pixels map onto exactly `p` new pixels (m / n reduced), so a window of the original whose edges are
    off + multiples of q maps onto whole new pixels: resizing that window alone gives what resizing the whole axis
    gives. Positions before `off` or past off + n map outside [0, m); the caller clips."""

    def __init__(self, n: int, m: int, off: int = 0):
        g = math.gcd(n, m)
        self.n, self.m, self.s, self.off = n, m, m / n, off
        self.q, self.p = n // g, m // g

    def point(self, v: float) -> float:
        """A pixel-index coordinate (pixel i's centre is i) on the new canvas."""
        return (v - self.off + 0.5) * self.s - 0.5

    def span(self, a: int, b: int) -> tuple[int, int]:
        """Pixel edges [a, b) on the new canvas, rounded outward (exact integer arithmetic)."""
        return (a - self.off) * self.m // self.n, -(-(b - self.off) * self.m // self.n)

    def window(self, a: int, b: int) -> tuple[int, int]:
        """The smallest period-aligned original window containing [a, b) (a scaled copy's never reaches beyond the
        canvas, n being a multiple of q; a view's may, and is zero-padded there)."""
        o = self.off
        return o + (a - o) // self.q * self.q, o - (-(b - o) // self.q) * self.q

    def out(self, a: int) -> int:
        """New-canvas position of an aligned original position `a`."""
        return (a - self.off) // self.q * self.p

    def clip(self, a: int, b: int) -> tuple[int, int, int, int]:
        """(span start, span end, clipped start, clipped end) of original edges [a, b); clipped to [0, m), empty
        when the part lies entirely outside."""
        x0, x1 = self.span(a, b)
        return x0, x1, max(x0, 0), min(x1, self.m)


def _premultiply(rgba: np.ndarray) -> np.ndarray:
    """float32 (h, w, 4): colour x alpha / 255 and alpha, the space in which averaging pixels is correct."""
    pm = rgba.astype(np.float32)
    pm[..., :3] *= pm[..., 3:4] * (1.0 / 255.0)
    return pm


def _unpremultiply(pm: np.ndarray) -> np.ndarray:
    """uint8 straight RGBA from premultiplied float32. The colour is divided by the ROUNDED alpha, so the renderer's
    own premultiplication (colour x alpha8 / 255) gives back the averaged premultiplied colour; fully transparent
    pixels get colour 0."""
    a8 = np.clip(np.rint(pm[..., 3]), 0.0, 255.0)
    rgb = pm[..., :3] * (255.0 / np.maximum(a8, 1.0))[..., None]
    rgb = np.clip(np.rint(rgb), 0.0, 255.0)
    rgb[a8 == 0] = 0.0
    out = np.empty(pm.shape[:2] + (4,), np.uint8)
    out[..., :3] = rgb
    out[..., 3] = a8
    return out


def _resample_placed(img: np.ndarray, x: int, y: int, ax: _Axis, ay: _Axis) -> np.ndarray:
    """The image placed with its top-left at canvas (x, y), area-resampled onto the new canvas over its outward-rounded
    rect (see _Axis.span); premultiplied float32 in, premultiplied float32 out."""
    h, w = img.shape[:2]
    x0, x1 = ax.span(x, x + w)
    y0, y1 = ay.span(y, y + h)
    wx0, wx1 = ax.window(x, x + w)
    wy0, wy1 = ay.window(y, y + h)
    if (wx0, wy0, wx1, wy1) == (x, y, x + w, y + h):
        win = img                        # already aligned (e.g. a base): no padded copy
    else:
        win = np.zeros((wy1 - wy0, wx1 - wx0) + img.shape[2:], np.float32)
        win[y - wy0:y - wy0 + h, x - wx0:x - wx0 + w] = img
    size = (ax.out(wx1) - ax.out(wx0), ay.out(wy1) - ay.out(wy0))
    # area averaging when shrinking; bilinear (the same pixel-centre map) when a view enlarges a small canvas
    interp = cv2.INTER_AREA if ax.s <= 1.0 and ay.s <= 1.0 else cv2.INTER_LINEAR
    small = cv2.resize(win, size, interpolation=interp)
    if small.ndim < win.ndim:            # cv2 drops a singleton channel axis
        small = small[..., None]
    ox, oy = ax.out(wx0), ay.out(wy0)
    return small[y0 - oy:y1 - oy, x0 - ox:x1 - ox]


class _Files:
    """The scaled images of the copy, by output path. Each (source image, use) pair is resampled once; a source used
    in two different ways (e.g. one eye sprite file placed in two eye rects: the sub-pixel phase differs) gets one
    output file per use, the first keeping the original name."""

    def __init__(self, pack: Pack, ax: _Axis, ay: _Axis):
        self.pack, self.ax, self.ay = pack, ax, ay
        self.images: dict[str, np.ndarray] = {}           # output path -> RGBA or gray uint8
        self._by_use: dict[tuple, str] = {}
        self._taken = set(pack.files)                      # never produce a name that another source file has

    def _name(self, src: str, use: tuple) -> str:
        if use in self._by_use:
            return self._by_use[use]
        rel, n = src, 1
        while rel in self.images or (rel != src and rel in self._taken):
            n += 1
            rel = f"{src[:-4]}-{n}.png"
        self._by_use[use] = rel
        return rel

    def placed(self, src: str, rect: list[int]) -> str:
        """An RGBA image at its rect's top-left (sprites, clips, overs; bases with rect [0, 0, W, H]), clipped to the
        new canvas exactly as _clip_rect clips the rect."""
        use = ("placed", src, rect[0], rect[1])
        rel = self._name(src, use)
        if rel not in self.images:
            img = self.pack.image(src)
            h, w = img.shape[:2]
            x0, _, cx0, cx1 = self.ax.clip(rect[0], rect[0] + w)
            y0, _, cy0, cy1 = self.ay.clip(rect[1], rect[1] + h)
            if cx0 >= cx1 or cy0 >= cy1:     # entirely outside the view: a transparent pixel on the edge
                self.images[rel] = np.zeros((1, 1) + img.shape[2:], np.uint8)
                return rel
            pm = _resample_placed(_premultiply(img), rect[0], rect[1], self.ax, self.ay)
            self.images[rel] = _unpremultiply(pm[cy0 - y0:cy1 - y0, cx0 - x0:cx1 - x0])
        return rel

    def iris(self, src: str, max_w: int, max_h: int) -> str:
        """An iris image: placed by its centre, so resized as a whole (at most the scaled eye rect's size)."""
        rel = self._name(src, ("iris", src))
        if rel not in self.images:
            img = self.pack.image(src)
            h, w = img.shape[:2]
            size = (min(max_w, max(1, round(w * self.ax.s))), min(max_h, max(1, round(h * self.ay.s))))
            pm = cv2.resize(_premultiply(img), size, interpolation=cv2.INTER_AREA)
            self.images[rel] = _unpremultiply(pm)
        return rel

    def mask(self, src: str) -> str:
        """A region mask: its luma x alpha value, area-resampled, stored as grayscale."""
        rel = self._name(src, ("mask", src))
        if rel not in self.images:
            m = mask_from_rgba(self.pack.image(src)).astype(np.float32)[..., None]
            small = _resample_placed(m, 0, 0, self.ax, self.ay)[..., 0]
            x0, y0 = self.ax.span(0, m.shape[1])[0], self.ay.span(0, m.shape[0])[0]
            small = small[-y0:-y0 + self.ay.m, -x0:-x0 + self.ax.m]   # the view's part (all of it for a scaled copy)
            self.images[rel] = np.clip(np.rint(small), 0, 255).astype(np.uint8)
        return rel


def _r(v: float) -> float:
    """Rounded for pack.json (1e-4 px is far below anything visible)."""
    return round(float(v), 4) + 0.0   # + 0.0 turns -0.0 into 0.0


def _scaled_doc(pack: Pack, ax: _Axis, ay: _Axis, files: _Files) -> dict:
    """The scaled copy's pack.json (resolved: every default explicit) and, through `files`, its images."""
    spec = pack.spec
    w2, h2 = ax.m, ay.m
    iso = math.sqrt(ax.s * ay.s)
    parts = spec["parts"]

    def rect(r: list[int]) -> list[int]:
        return _clip_rect(ax, ay, r)

    def sprites(named: dict[str, str], r: list[int]) -> dict[str, str]:
        return {name: files.placed(path, r) for name, path in named.items()}

    # ---- parts
    eyes = []
    for e in parts["eyes"]:
        r, r2 = e["rect"], rect(e["rect"])
        part: dict[str, Any] = {"name": e["name"], "rect": r2, "states": sprites(e["states"], r)}
        iris = e["iris"]
        if iris:
            centers = []
            for cx, cy in iris["centers"]:   # clamped: a centre on the old rect's edge may round just outside it
                centers.append([_r(min(max(ax.point(cx), r2[0]), r2[0] + r2[2])),
                                _r(min(max(ay.point(cy), r2[1]), r2[1] + r2[3]))])
            out = {"image": files.iris(iris["image"], r2[2], r2[3]), "centers": centers,
                   "range": [_r(iris["range"][0] * ax.s), _r(iris["range"][1] * ay.s)]}
            for key in ("clip", "over"):
                if iris[key]:
                    out[key] = sprites(iris[key], r)
            part["iris"] = out
        eyes.append(part)
    mouth = parts["mouth"]
    new_parts: dict[str, Any] = {"eyes": eyes,
                                 "mouth": {"rect": rect(mouth["rect"]), "shapes": sprites(mouth["shapes"],
                                                                                         mouth["rect"])}}
    if parts["brows"]:
        brows = parts["brows"]
        new_parts["brows"] = {"rect": rect(brows["rect"]), "states": sprites(brows["states"], brows["rect"])}
    new_parts["overlays"] = {name: {"rect": rect(o["rect"]), "image": files.placed(o["image"], o["rect"])}
                             for name, o in parts["overlays"].items()}

    # ---- variants (bases and sprite overrides; rects, centres and range are shared with the top-level parts)
    canvas = [0, 0, pack.size[0], pack.size[1]]
    variants = []
    W, H = pack.size
    for v in spec["variants"]:
        entry: dict[str, Any] = {"id": v["id"], "label": v["label"], "base": files.placed(v["base"], canvas),
                                 "background": list(v["background"])}
        ov, new_ov = v["parts"], {}
        if ov.get("eyes"):
            new_ov["eyes"] = []
            for idx, eo in sorted(ov["eyes"].items()):
                part = parts["eyes"][idx]
                r, r2 = part["rect"], rect(part["rect"])
                e_out: dict[str, Any] = {"name": part["name"]}
                if "states" in eo:
                    e_out["states"] = sprites(eo["states"], r)
                if "iris" in eo:
                    io: dict[str, Any] = {}
                    if "image" in eo["iris"]:
                        io["image"] = files.iris(eo["iris"]["image"], r2[2], r2[3])
                    for key in ("clip", "over"):
                        if key in eo["iris"]:
                            io[key] = sprites(eo["iris"][key], r)
                    e_out["iris"] = io
                new_ov["eyes"].append(e_out)
        if "mouth" in ov:
            new_ov["mouth"] = {"shapes": sprites(ov["mouth"]["shapes"], mouth["rect"])}
        if "brows" in ov:
            new_ov["brows"] = {"states": sprites(ov["brows"]["states"], parts["brows"]["rect"])}
        if ov.get("overlays"):
            new_ov["overlays"] = {name: {"image": files.placed(o["image"], parts["overlays"][name]["rect"])}
                                  for name, o in ov["overlays"].items()}
        if new_ov:
            entry["parts"] = new_ov
        variants.append(entry)

    # ---- rig (resolved, so every default is explicit and scaled from the exact original value)
    rig = spec["rig"]
    regions = {}
    for name, rg in rig["regions"].items():
        if "mask" in rg:
            regions[name] = {"mask": files.mask(rg["mask"])}
        elif "ellipse" in rg:
            cx, cy, rx, ry = rg["ellipse"]
            regions[name] = {"ellipse": [_r(ax.point(cx)), _r(ay.point(cy)), max(1e-4, _r(rx * ax.s)),
                                         max(1e-4, _r(ry * ay.s))], "feather": _r(rg["feather"] * iso)}
        else:
            x, y, w, h = rg["rect"]
            regions[name] = {"rect": [_r(ax.point(x)), _r(ay.point(y)), max(1e-4, _r(w * ax.s)),
                                      max(1e-4, _r(h * ay.s))], "feather": _r(rg["feather"] * iso)}
    nx, ny = rig["neck"]
    deformers = {name: [{"at": [_r(ax.point(p["at"][0])), _r(ay.point(p["at"][1]))],
                         "radius": max(0.5, _r(p["radius"] * iso)),
                         "move": [_r(p["move"][0] * ax.s), _r(p["move"][1] * ay.s)]} for p in points]
                 for name, points in rig["deformers"].items()}
    pins = rig.get("pin_edges", [True, True, True, True])
    # an edge of the copy stays pinned only where it is an edge of the original canvas (a view's crop edges move)
    pins = [pins[0] and ax.off == 0, pins[1] and ay.off == 0, pins[2] and ax.off + ax.n == W,
            pins[3] and ay.off + ay.n == H]
    new_rig = {
        "regions": regions,
        "neck": [_r(min(max(ax.point(nx), 0.0), w2 - 1.0)), _r(min(max(ay.point(ny), 0.0), h2 - 1.0))],
        "pin_margin": _r(min(max(rig["pin_margin"] * iso, 1.0), min(w2, h2) / 2)),
        "pin_edges": pins,
        "motion_scale": _r(rig.get("motion_scale", min(W, H) / 512.0) * iso),
        "head": {"turn_px": _r(rig["head"]["turn_px"] * ax.s), "face_turn_px": _r(rig["head"]["face_turn_px"] * ax.s)},
        "breath": {"amp_px": _r(rig["breath"]["amp_px"] * ay.s),
                   "ground": _r(max(ay.point(rig["breath"].get("ground", float(H))),
                                    ay.point(ny) + 1.0))},
        "deformers": deformers,
    }
    return {"format": spec["format"], "version": spec["version"], "id": spec["id"], "label": spec["label"],
            "size": [w2, h2], "background": list(spec["background"]), "variants": variants, "parts": new_parts,
            "rig": new_rig, "expressions": copy.deepcopy(spec["expressions"]), "idle": copy.deepcopy(spec["idle"])}


def _clip_rect(ax: _Axis, ay: _Axis, r: list[int]) -> list[int]:
    """A part rect on the new canvas: edges rounded outward, clipped to the canvas; a rect entirely outside becomes
    1x1 on the nearest edge (its images are transparent there, see _Files.placed)."""
    _, _, x0, x1 = ax.clip(r[0], r[0] + r[2])
    _, _, y0, y1 = ay.clip(r[1], r[1] + r[3])
    if x0 >= x1 or y0 >= y1:
        x0, y0 = min(max(x0, 0), ax.m - 1), min(max(y0, 0), ay.m - 1)
        return [x0, y0, 1, 1]
    return [x0, y0, x1 - x0, y1 - y0]


# ------------------------------------------------------------------------------------------------------------ cache

def _meta(pack: Pack, side: int | None, size: tuple[int, int], frame: list[int] | None = None) -> dict:
    """What a cached copy records about its origin (pack.json key META_KEY); a mismatch means rebuild."""
    return {"from": pack.sha256, "from_size": list(pack.size), "side": side,
            "frame": list(frame) if frame else [0, 0, pack.size[0], pack.size[1]], "size": list(size),
            "scaler": SCALER_VERSION}


def _load_cached(directory: str, meta: dict) -> Pack | None:
    """The cached copy in `directory` if it is complete, intact and built from the same source by this scaler.

    Every copy this module writes has a SHA256SUMS file, and load_pack verifies it only when it exists, so a copy
    without one (deleted or never finished) is not trusted: it is rebuilt."""
    if not os.path.isdir(directory) or os.path.islink(directory):
        return None
    sums = os.path.join(directory, SUMS_FILE)
    if not os.path.isfile(sums) or os.path.islink(sums):
        return None
    try:
        with open(os.path.join(directory, "pack.json"), "rb") as fh:
            doc = json.loads(fh.read().decode("utf-8"))
        if not isinstance(doc, dict) or doc.get(META_KEY) != meta:
            return None
        p = load_pack(directory)   # verifies SHA256SUMS: a partial or altered copy fails here
    except (OSError, ValueError):  # PackError and JSON errors are ValueErrors
        return None
    return p if list(p.size) == meta["size"] else None


def _encode(img: np.ndarray) -> bytes:
    if img.ndim == 3:
        img = cv2.cvtColor(img, cv2.COLOR_RGBA2BGRA)
    ok, data = cv2.imencode(".png", img, [cv2.IMWRITE_PNG_COMPRESSION, PNG_LEVEL])
    if not ok:
        raise OSError("cannot encode a PNG image")
    return data.tobytes()


def _write_tree(directory: str, doc: dict, images: dict[str, np.ndarray]) -> None:
    """pack.json, the images and SHA256SUMS into an empty `directory`."""
    hashes = {}
    for rel, img in sorted(images.items()):
        data = _encode(img)
        full = os.path.join(directory, *rel.split("/"))
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "wb") as fh:
            fh.write(data)
        hashes[rel] = hashlib.sha256(data).hexdigest()
    text = dump_json(doc).encode("utf-8")
    with open(os.path.join(directory, "pack.json"), "wb") as fh:
        fh.write(text)
    hashes["pack.json"] = hashlib.sha256(text).hexdigest()
    with open(os.path.join(directory, SUMS_FILE), "w", encoding="utf-8") as fh:
        fh.write(sha256_listing(hashes))


def _build(pack: Pack, frame: list[int], size: tuple[int, int], cache_dir: str, final: str, meta: dict,
           name_tag: str) -> Pack:
    """Builds the copy into a temporary directory, validates it, renames it to `final` (replacing an outdated or
    damaged copy there) and returns it loaded. The caller holds the entry's lock (_entry_lock), so no other process
    reads, builds or replaces `final` meanwhile."""
    _remove_stale_temps(cache_dir)
    tag = f"{pack.sha256[:16]}-{name_tag}-{os.getpid()}-{uuid.uuid4().hex[:8]}"
    tmp = os.path.join(cache_dir, f".tmp-{tag}")
    old = os.path.join(cache_dir, f".old-{tag}")
    os.mkdir(tmp)
    try:
        ax, ay = _Axis(frame[2], size[0], frame[0]), _Axis(frame[3], size[1], frame[1])
        files = _Files(pack, ax, ay)
        doc = _scaled_doc(pack, ax, ay, files)
        doc[META_KEY] = meta
        _write_tree(tmp, doc, files.images)
        built = load_pack(tmp)       # the same validation any pack gets: a scaler bug surfaces here, not in a call
        if built.size != size:
            raise PackError(f"scaled copy is {built.size[0]}x{built.size[1]}, expected {size[0]}x{size[1]}")
        if os.path.lexists(final):   # an outdated or damaged copy (the caller found no usable one): moved aside
            os.rename(final, old)
        os.rename(tmp, final)
        return load_pack(final)
    finally:
        # whatever happened, no scratch is left behind (a crash between the renames leaves .old-*, which is removed
        # once stale, and no `final`, which the next call rebuilds)
        for path in (tmp, old):
            if os.path.lexists(path):
                _remove(path)


@contextlib.contextmanager
def _entry_lock(cache_dir: str, name: str) -> Iterator[str | None]:
    """Exclusive cross-process lock on the cache entry `name` ("<sha16>-<side>"): an flock on the empty file
    cache_dir/.lock-<name>, held until the block ends. Yields the lock file's path (None where fcntl is missing: there
    is no cross-process lock, only the caller's thread lock).

    prune unlinks a lock file while holding it, so a process that was waiting on it may end up holding a lock on an
    unlinked file. After locking, the path must therefore still name the very file that was locked (same device and
    inode); otherwise the lock is dropped and taken again on the file now at the path."""
    if fcntl is None:   # pragma: no cover - not on the supported platforms
        yield None
        return
    path = os.path.join(cache_dir, f".lock-{name}")
    flags = os.O_RDWR | os.O_CREAT | getattr(os, "O_CLOEXEC", 0) | getattr(os, "O_NOFOLLOW", 0)
    while True:
        fd = os.open(path, flags, 0o600)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX)
            held = os.fstat(fd)
            try:
                now = os.stat(path, follow_symlinks=False)
            except FileNotFoundError:
                now = None
        except BaseException:
            os.close(fd)
            raise
        if now is not None and (now.st_dev, now.st_ino) == (held.st_dev, held.st_ino):
            break
        os.close(fd)   # the file was unlinked (and maybe recreated) while we waited: lock the current one
    try:
        yield path
    finally:
        os.close(fd)   # closing the descriptor releases the flock


def _age(path: str, now: float) -> float:
    try:
        return now - os.lstat(path).st_mtime
    except OSError:
        return 0.0


def _remove_stale_temps(cache_dir: str) -> None:
    """Scratch directories of builds that crashed (older than STALE_TMP_S); a running build's are recent."""
    now = time.time()
    try:
        names = os.listdir(cache_dir)
    except OSError:
        return
    for name in names:
        if _TEMP_RE.match(name):
            path = os.path.join(cache_dir, name)
            if _age(path, now) > STALE_TMP_S:
                _remove(path)


def _remove(path: str) -> None:
    """Deletes one cache entry by its exact path (a link or file is unlinked, never followed)."""
    try:
        if os.path.islink(path) or not os.path.isdir(path):
            os.unlink(path)
        else:
            shutil.rmtree(path)
    except FileNotFoundError:
        pass


# -------------------------------------------------------------------------------------------------- FrameState math

def _mul(v: Any, k: float) -> Any:
    """float(v) * k when the renderer reads v as a number (render._finite), else v unchanged (the renderer draws 0)."""
    try:
        f = float(v)
    except (TypeError, ValueError, OverflowError):
        return v
    return f * k if math.isfinite(f) else v


def _mul2(v: Any, kx: float, ky: float) -> Any:
    """A pair converted per component as render._pair reads it; v unchanged when it is not a pair."""
    try:
        a, b = v
    except (TypeError, ValueError):
        return v
    return _mul(a, kx), _mul(b, ky)
