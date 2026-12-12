"""`python -m rig2d.importer`: build a character pack from loose PNGs, or check one (DESIGN.md section 4).

    python -m rig2d.importer --base BASE.png --sprites SPRITE_DIR --rects RECTS.json --out PACK_DIR
                             [--id ID] [--label L] [--rig RIG.json] [--preview SHEET.png] [--force]
    python -m rig2d.importer --check PACK_DIR [--preview SHEET.png]

Building means: read RECTS.json (layout plus any pack.json section), find the sprites by name in SPRITE_DIR, cut
canvas-sized layers down to their rects, derive whatever the artist did not specify (rig regions, iris centres and
range, expression looks) with the documented heuristics below, copy everything into the canonical layout as RGBA (or
grayscale mask) PNGs, write pack.json and SHA256SUMS, and validate the result with rig2d.pack.load_pack before it
replaces PACK_DIR. Any problem exits non-zero with a one-line reason; nothing is left half-written.

Heuristics (all documented in docs/PACK_FORMAT.md, "Import"): with E the union of the eye rects, M the mouth rect and
fh = M.bottom - E.top (the eye-top to mouth-bottom span), calibrated so the reference layout (eyes 320x92 at
(88,156), mouth 64x48 at (221,286)) reproduces the reference rig of DESIGN.md:
  head  ellipse centred (cx, mid - 0.085 fh), radii (max(0.55 E.w, 0.75 fh), 0.93 fh), feather 0.25 fh
  face  ellipse centred (cx, mid - 0.03 fh),  radii (max(0.375 E.w, 0.5 fh), 0.56 fh), feather 0.2 fh
  body  rect from y = M.bottom + 0.26 fh to the canvas bottom, full width, feather 0.34 fh
  neck  (cx, M.bottom + 0.34 fh); turn_px 0.017 fh, face_turn_px 0.04 fh, breath amp_px 0.009 fh,
        pin_margin 16 px x min(W, H) / 512
  smile_corners deformer at the mouth's left/right ends (5% in from the rect sides, 42% down), radius M.w / 4,
        moving out by 0.006 fh and up by 0.017 fh
where cx is the mean of the eye and mouth rect centres' x and mid = (E.top + M.bottom) / 2.
Iris: a full-canvas or eye-rect-sized iris image is a layer, cropped to its drawing (see iris_image); missing centres
are the eye openings' centroids, or the layer's drawings when there is one per opening; missing range is 1/4 of
(opening size - iris size).

Every RECTS.json value the importer reads is type-checked, and the --preview path is checked before anything is
built, so bad input always ends in one `error: <reason>` line with exit status 1.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import sys
from typing import Any

import cv2
import numpy as np

from rig2d.pack import (NAME_RE, REGION_NAMES, SUMS_FILE, VARIANT_RE, Pack, PackError, decode_png, dump_json,
                        load_pack, mask_from_rgba, sha256_listing)

RECTS_KEYS = ("size", "id", "label", "background", "eyes", "iris", "mouth", "brows", "overlays", "rig",
              "expressions", "idle", "variants", "poster")
RESERVED_EYE_NAMES = re.compile(r"^(iris|clip|over)(_.*)?$")   # eyes_iris / eyes_clip_<state> are not states
SAFE_OUT_REL = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]*(/[A-Za-z0-9][A-Za-z0-9_.-]*)*\.png$")  # canonical file names
LAYER_SIZE_TOLERANCE = 2      # px: iris blobs in one layer may differ this much (anti-aliasing at other sub-pixels)


class ImportFailure(Exception):
    """Any import problem; the message is the one line printed before exiting non-zero."""


class _Sources:
    """Sprite lookup in SPRITE_DIR (relative paths, both `<prefix>_<name>.png` and `<prefix>/<name>.png` forms)."""

    def __init__(self, root: str):
        self.root = root
        self._cache: dict[str, np.ndarray] = {}

    def full(self, rel: str) -> str:
        return os.path.join(self.root, *rel.split("/"))

    def exists(self, rel: str) -> bool:
        return os.path.isfile(self.full(rel))

    def load(self, rel: str, field: str) -> np.ndarray:
        """RGBA uint8 of a sprite file (relative to SPRITE_DIR, or absolute)."""
        path = rel if os.path.isabs(rel) else self.full(rel)
        if path not in self._cache:
            try:
                with open(path, "rb") as fh:
                    data = fh.read()
            except OSError as e:
                raise ImportFailure(f"{path} ({field}): cannot read ({e.strerror})") from None
            except ValueError as e:  # e.g. an embedded NUL in a file name from RECTS.json
                raise ImportFailure(f"{path!r} ({field}): cannot read ({e})") from None
            try:
                self._cache[path] = decode_png(data, f"{path} ({field})")
            except PackError as e:
                raise ImportFailure(str(e)) from None
        return self._cache[path]

    def discover(self, prefix: str, sub: str = "", exclude: re.Pattern | None = None,
                 folder: str | None = None) -> dict[str, str]:
        """{name: relpath} of `<sub><prefix>_<name>.png` and `<sub><folder>/<name>.png` (folder defaults to prefix);
        both forms for one name is an error (the importer would otherwise silently pick one)."""
        found: dict[str, str] = {}
        candidates = []
        flat_dir = self.full(sub) if sub else self.root
        folder = folder or prefix
        try:
            if os.path.isdir(flat_dir):
                for fn in sorted(os.listdir(flat_dir)):
                    if fn.startswith(prefix + "_") and fn.lower().endswith(".png"):
                        candidates.append((fn[len(prefix) + 1:-4], f"{sub}{fn}"))
            if os.path.isdir(self.full(f"{sub}{folder}")):
                for fn in sorted(os.listdir(self.full(f"{sub}{folder}"))):
                    if fn.lower().endswith(".png"):
                        candidates.append((fn[:-4], f"{sub}{folder}/{fn}"))
        except OSError as e:
            raise ImportFailure(f"{e.filename}: cannot list the directory ({e.strerror})") from None
        for name, rel in candidates:
            if not NAME_RE.match(name) or (exclude is not None and exclude.match(name)):
                continue
            if name in found:
                raise ImportFailure(f"{self.root}: both {found[name]} and {rel} exist for {prefix} {name!r}; "
                                    f"keep one")
            found[name] = rel
        return found


def _show(v: Any) -> str:
    """Short JSON rendering of a RECTS.json value for an error message."""
    text = json.dumps(v, ensure_ascii=False)
    return text if len(text) <= 60 else text[:57] + "..."


def _obj(v: Any, field: str, keys: tuple[str, ...]) -> dict:
    if not isinstance(v, dict):
        raise ImportFailure(f"RECTS.json: {field}: expected an object, got {_show(v)}")
    for k in v:
        if k not in keys and not _is_extension_key(k):
            raise ImportFailure(f"RECTS.json: {field}: unknown key {k!r} (expected one of {', '.join(keys)})")
    return v


def _file(v: Any, field: str) -> str:
    """A file name given in RECTS.json: a non-empty string (relative to SPRITE_DIR unless said otherwise)."""
    if not isinstance(v, str) or not v:
        raise ImportFailure(f"RECTS.json: {field}: expected a file name (a string), got {_show(v)}")
    return v


def _is_extension_key(key: str) -> bool:
    """Keys starting with "_" or "x-" are comments/extensions, ignored like in pack.json."""
    return key.startswith("_") or key.startswith("x-")


def _rect(v: Any, field: str, size: tuple[int, int]) -> list[int]:
    w, h = size
    if (not isinstance(v, list) or len(v) != 4 or not all(isinstance(c, int) and not isinstance(c, bool) for c in v)
            or v[2] < 1 or v[3] < 1 or v[0] < 0 or v[1] < 0 or v[0] + v[2] > w or v[1] + v[3] > h):
        raise ImportFailure(f"RECTS.json: {field}: expected [x, y, w, h] (integers) inside the {w}x{h} canvas, "
                            f"got {_show(v)}")
    return v


def _alpha_bbox(images: list[np.ndarray]) -> list[int] | None:
    """Union bounding box [x, y, w, h] of nonzero alpha over canvas-sized layers (None when all are empty)."""
    alpha = np.zeros(images[0].shape[:2], bool)
    for img in images:
        alpha |= img[..., 3] > 0
    ys, xs = np.nonzero(alpha)
    if len(xs) == 0:
        return None
    return [int(xs.min()), int(ys.min()), int(xs.max() - xs.min() + 1), int(ys.max() - ys.min() + 1)]


class _Builder:
    """Collects canonical output files ({relpath: image}) and the pack.json document."""

    def __init__(self, src: _Sources, size: tuple[int, int]):
        self.src = src
        self.size = size
        self.files: dict[str, np.ndarray] = {}

    def fit(self, img: np.ndarray, rect: list[int], field: str, rel: str) -> np.ndarray:
        """A rect-sized sprite as is; a canvas-sized layer cut to the rect; anything else is an error."""
        x, y, w, h = rect
        if img.shape[:2] == (h, w):
            return img
        if (img.shape[1], img.shape[0]) == self.size:
            return np.ascontiguousarray(img[y:y + h, x:x + w])
        raise ImportFailure(f"{self.src.full(rel)} ({field}): image is {img.shape[1]}x{img.shape[0]}, expected "
                            f"{w}x{h} (the rect) or {self.size[0]}x{self.size[1]} (a full-canvas layer)")

    def add(self, out_rel: str, img: np.ndarray) -> str:
        """Registers an output file. Every name segment comes from a validated name, so this never fails in
        practice; the check guarantees nothing is ever written outside the output directory."""
        if not SAFE_OUT_REL.match(out_rel) or any(seg in (".", "..") for seg in out_rel.split("/")):
            raise ImportFailure(f"refusing to write {out_rel!r}: not a plain relative file name")
        self.files[out_rel] = img
        return out_rel

    def part_rect(self, given: Any, field: str, files: dict[str, str]) -> list[int]:
        """The explicit rect, or the alpha bounding box of canvas-sized layers when none is given."""
        if given is not None:
            return _rect(given, field, self.size)
        imgs = [self.src.load(rel, field) for rel in files.values()]
        if not imgs or any((im.shape[1], im.shape[0]) != self.size for im in imgs):
            raise ImportFailure(f"RECTS.json: {field}: missing (needed unless every sprite of the part is a "
                                f"full-canvas {self.size[0]}x{self.size[1]} layer)")
        box = _alpha_bbox(imgs)
        if box is None:
            raise ImportFailure(f"{field}: every sprite of the part is fully transparent")
        return box


def _files(spec: Any, field: str, discovered: dict[str, str]) -> dict[str, str]:
    """Explicit {name: file} from RECTS.json merged over the discovered ones (explicit wins)."""
    out = dict(discovered)
    if spec is not None:
        if not isinstance(spec, dict):
            raise ImportFailure(f"RECTS.json: {field}: expected an object {{name: file}}, got {_show(spec)}")
        for name, rel in spec.items():
            if _is_extension_key(name):
                continue
            if not NAME_RE.match(name):
                raise ImportFailure(f"RECTS.json: {field}: expected names matching {NAME_RE.pattern}, got {name!r}")
            out[name] = _file(rel, f"{field}.{name}")
    return out


def derive_rig(size: tuple[int, int], eye_rects: list[list[int]], mouth_rect: list[int]) -> dict:
    """Rig defaults from the eye and mouth rects (the heuristics in the module docstring / PACK_FORMAT.md)."""
    w, h = size
    ex0 = min(r[0] for r in eye_rects)
    ex1 = max(r[0] + r[2] for r in eye_rects)
    ey0 = min(r[1] for r in eye_rects)
    ey1 = max(r[1] + r[3] for r in eye_rects)
    mx, my, mw, mh = mouth_rect
    my1 = my + mh
    fh = max(my1 - ey0, 8)
    cx = ((ex0 + ex1) / 2 + (mx + mw / 2)) / 2
    mid = (ey0 + my1) / 2
    ew = ex1 - ex0
    body_top = min(my1 + 0.26 * fh, h - 1.0)
    r2 = lambda v: round(float(v), 2)  # noqa: E731 - keep pack.json readable
    return {
        "regions": {
            "head": {"ellipse": [r2(cx), r2(mid - 0.085 * fh), r2(max(0.55 * ew, 0.75 * fh)), r2(0.93 * fh)],
                     "feather": r2(0.25 * fh)},
            "face": {"ellipse": [r2(cx), r2(mid - 0.03 * fh), r2(max(0.375 * ew, 0.5 * fh)), r2(0.56 * fh)],
                     "feather": r2(0.2 * fh)},
            "body": {"rect": [0, r2(body_top), w, r2(h - body_top)], "feather": r2(0.34 * fh)},
        },
        "neck": [r2(min(max(cx, 0), w - 1)), r2(min(my1 + 0.34 * fh, h - 1))],
        "pin_margin": max(1, round(16 * min(w, h) / 512)),
        "head": {"turn_px": r2(0.017 * fh), "face_turn_px": r2(0.04 * fh)},
        "breath": {"amp_px": r2(0.009 * fh)},
        "deformers": {"smile_corners": [
            {"at": [r2(mx + 0.05 * mw), r2(my + 0.42 * mh)], "radius": r2(mw / 4), "move": [r2(-0.006 * fh),
                                                                                          r2(-0.017 * fh)]},
            {"at": [r2(mx + 0.95 * mw), r2(my + 0.42 * mh)], "radius": r2(mw / 4), "move": [r2(0.006 * fh),
                                                                                          r2(-0.017 * fh)]}]},
    }


def derive_iris(clip: np.ndarray, rect: list[int], iris: np.ndarray) -> tuple[list[list[float]], list[float]]:
    """Iris centres = centroids of the eye openings (connected parts of the clip >= 50% covering >= 10% of the
    largest), range = 1/4 of (opening size - iris size) per axis, at least 1 px."""
    n, _, stats, cents = cv2.connectedComponentsWithStats((clip >= 128).astype(np.uint8), connectivity=8)
    comps = [i for i in range(1, n)]
    if not comps:
        raise ImportFailure("iris: cannot derive iris centres: the open eye has no opaque area (give iris.centers)")
    largest = max(stats[i, cv2.CC_STAT_AREA] for i in comps)
    comps = sorted((i for i in comps if stats[i, cv2.CC_STAT_AREA] >= 0.1 * largest), key=lambda i: cents[i][0])
    ih, iw = iris.shape[:2]
    centers = [[round((rect[0] + cents[i][0]) * 2) / 2, round((rect[1] + cents[i][1]) * 2) / 2] for i in comps]
    rx = np.mean([stats[i, cv2.CC_STAT_WIDTH] - iw for i in comps]) / 4
    ry = np.mean([stats[i, cv2.CC_STAT_HEIGHT] - ih for i in comps]) / 4
    return centers, [round(max(1.0, float(rx)), 1), round(max(1.0, float(ry)), 1)]


def _layer_blobs(alpha: np.ndarray) -> list[list[int]]:
    """Bounding boxes [x, y, w, h] of the separate drawings in a layer, left to right: the 8-connected areas of
    non-zero alpha, with areas whose boxes overlap merged (so an iris drawn as a ring plus a pupil, or with a
    detached highlight, is one drawing)."""
    n, _, stats, _ = cv2.connectedComponentsWithStats((alpha > 0).astype(np.uint8), connectivity=8)
    boxes = [[int(stats[i, 0]), int(stats[i, 1]), int(stats[i, 0] + stats[i, 2]), int(stats[i, 1] + stats[i, 3])]
             for i in range(1, n)]
    merged = True
    while merged:
        merged = False
        for i in range(len(boxes)):
            for j in range(i + 1, len(boxes)):
                a, b = boxes[i], boxes[j]
                if a[0] < b[2] and b[0] < a[2] and a[1] < b[3] and b[1] < a[3]:
                    boxes[i] = [min(a[0], b[0]), min(a[1], b[1]), max(a[2], b[2]), max(a[3], b[3])]
                    del boxes[j]
                    merged = True
                    break
            if merged:
                break
    return [[x0, y0, x1 - x0, y1 - y0] for x0, y0, x1, y1 in sorted(boxes)]


def iris_image(img: np.ndarray, rect: list[int], size: tuple[int, int], where: str
               ) -> tuple[np.ndarray, list[list[float]]]:
    """The iris image to store, and the iris centres a layer shows inside `rect` (canvas coordinates).

    A full-canvas (W x H) or eye-rect-sized iris is a layer exported from a paint program: the iris sits where it
    rests on the face, not centred in the image, and storing it whole would hide it (the image centre lands on the
    iris centre) and multiply the renderer's per-pack iris memory. Such a layer is split into its separate drawings
    (one iris per eye, or just one); they must have the same size within LAYER_SIZE_TOLERANCE px, the iris image is
    the first one inside the rect (else the leftmost) cropped to its bounding box, and the drawings' centres inside
    the rect are returned so they can seed the centres. Any other image is the iris itself (returned as is, no
    centres) and must fit the eye rect."""
    x, y, w, h = rect
    got = (img.shape[1], img.shape[0])
    if got == size:
        offset = (0, 0)
    elif got == (w, h):
        offset = (x, y)
    elif got[0] <= w and got[1] <= h:
        return img, []
    else:
        raise ImportFailure(f"{where}: image is {got[0]}x{got[1]}, expected the iris itself (at most the eye rect's "
                            f"{w}x{h}) or a full-canvas {size[0]}x{size[1]} layer")
    blobs = _layer_blobs(img[..., 3])
    if not blobs:
        raise ImportFailure(f"{where}: the iris layer is fully transparent")
    sizes = sorted({(bw, bh) for _, _, bw, bh in blobs})
    widths, heights = [bw for bw, _ in sizes], [bh for _, bh in sizes]
    if max(widths) - min(widths) > LAYER_SIZE_TOLERANCE or max(heights) - min(heights) > LAYER_SIZE_TOLERANCE:
        raise ImportFailure(f"{where}: the iris layer holds {len(blobs)} drawings of different sizes "
                            f"({', '.join(f'{bw}x{bh}' for bw, bh in sizes)}); draw the same iris on every eye, "
                            f"or export just one")
    # Centres in the renderer's convention: the image centre ((w-1)/2, (h-1)/2) in pixel-index coordinates, so the
    # cropped iris drawn at gaze (0, 0) lands exactly on the pixels it occupies in the layer.
    centres = [[offset[0] + bx + (bw - 1) / 2, offset[1] + by + (bh - 1) / 2] for bx, by, bw, bh in blobs]
    inside = [i for i, (cx, cy) in enumerate(centres) if x <= cx <= x + w and y <= cy <= y + h]
    bx, by, bw, bh = blobs[inside[0] if inside else 0]
    return np.ascontiguousarray(img[by:by + bh, bx:bx + bw]), [centres[i] for i in inside]


def derive_expressions(eye_states: set[str], mouth_shapes: set[str], brow_states: set[str], overlays: set[str],
                       deformers: set[str], has_iris: bool) -> dict:
    """Default looks for the contract's face expressions, using only what the pack has."""
    looks = {
        "smile": {"eyes": "smile" if "smile" in eye_states else None,
                  "mouth_rest": "smile" if "smile" in mouth_shapes else None,
                  "overlays": {"blush": 0.8} if "blush" in overlays else None,
                  "deform": {"smile_corners": 1} if "smile_corners" in deformers else None},
        "surprised": {"eyes": "wide" if "wide" in eye_states else None,
                      "brows": "up" if "up" in brow_states else None},
        "thinking": {"brows": "knit" if "knit" in brow_states else None, "gaze": [0.7, -0.8] if has_iris else None},
        "eyes_wide": {"eyes": "wide" if "wide" in eye_states else None,
                      "brows": "up" if "up" in brow_states else None},
    }
    out = {}
    for name, look in looks.items():
        look = {k: v for k, v in look.items() if v is not None}
        if look:
            out[name] = look
    return out


def _merge(base: dict, over: dict) -> dict:
    """Rig merge: nested objects merge key by key, except regions/deformer entries, which replace whole."""
    out = dict(base)
    for k, v in over.items():
        if isinstance(v, dict) and isinstance(out.get(k), dict) and k in ("regions", "head", "breath", "deformers"):
            out[k] = {**out[k], **v}
        else:
            out[k] = v
    return out


def _read_json(path: str, what: str) -> dict:
    try:
        with open(path, encoding="utf-8") as fh:
            doc = json.load(fh)
    except OSError as e:
        raise ImportFailure(f"{path}: cannot read {what} ({e.strerror})") from None
    except (ValueError, RecursionError) as e:  # JSONDecodeError, UnicodeDecodeError, absurd nesting
        raise ImportFailure(f"{path}: invalid JSON in {what}: {e}") from None
    if not isinstance(doc, dict):
        raise ImportFailure(f"{path}: {what} must be a JSON object")
    return doc


def build(base: str, sprites: str, rects: str, out: str, pack_id: str | None = None, label: str | None = None,
          rig: str | None = None, preview: str | None = None, force: bool = False) -> Pack:
    """Builds the pack into `out` (see the module docstring); returns the loaded Pack."""
    if preview:
        check_preview_path(preview)
        real_out, real_preview = os.path.realpath(out), os.path.realpath(preview)
        if os.path.commonpath([real_out, real_preview]) == real_out:
            raise ImportFailure(f"{preview}: --preview must not be inside the output directory {out} (it is "
                                f"replaced by the new pack)")
    doc = _obj(_read_json(rects, "RECTS.json"), "(top level)", RECTS_KEYS)
    if not os.path.isdir(sprites):
        raise ImportFailure(f"{sprites}: sprite directory not found")
    src = _Sources(sprites)
    base_img = src.load(os.path.abspath(base), "--base")
    size = (base_img.shape[1], base_img.shape[0])
    if "size" in doc and doc["size"] != list(size):
        raise ImportFailure(f"RECTS.json: size: {json.dumps(doc['size'])} but {base} is {size[0]}x{size[1]}")
    b = _Builder(src, size)
    pack: dict[str, Any] = {"format": "rig2d-pack", "version": 1,
                            "id": pack_id or doc.get("id", "pack"), "label": label or doc.get("label", ""),
                            "size": list(size)}
    if not pack["label"]:
        pack["label"] = pack["id"]
    if "background" in doc:
        pack["background"] = doc["background"]

    # ---- eyes (one part named "eyes", or a list of named parts)
    eyes_doc = doc.get("eyes", {})
    eyes_list = eyes_doc if isinstance(eyes_doc, list) else [eyes_doc]
    multi = len(eyes_list) > 1
    eye_parts = []
    for i, e in enumerate(eyes_list):
        field = f"eyes[{i}]" if multi else "eyes"
        e = _obj(e, field, ("name", "rect", "states", "iris"))
        name = e.get("name", "eyes" if i == 0 else f"eyes{i + 1}")
        if not isinstance(name, str) or not NAME_RE.match(name):
            raise ImportFailure(f"RECTS.json: {field}.name: expected a name, got {json.dumps(name)}")
        states = _files(e.get("states"), f"{field}.states", src.discover(name, exclude=RESERVED_EYE_NAMES))
        missing = [s for s in ("open", "half", "closed") if s not in states]
        if missing:
            raise ImportFailure(f"{sprites}: missing eye sprites for {name}: "
                                f"{', '.join(f'{name}_{s}.png' for s in missing)} (or {name}/<state>.png)")
        rect = b.part_rect(e.get("rect"), f"{field}.rect", states)
        out_dir = f"eyes/{name}/" if multi else "eyes/"
        part: dict[str, Any] = {"name": name, "rect": rect, "states": {}}
        cut: dict[str, np.ndarray] = {}
        for state, rel in sorted(states.items()):
            cut[state] = b.fit(src.load(rel, f"{field}.states.{state}"), rect, f"{field}.states.{state}", rel)
            part["states"][state] = b.add(f"{out_dir}{state}.png", cut[state])
        if "iris" in doc and (multi or "iris" in e):
            raise ImportFailure("RECTS.json: iris: the top-level iris is a shorthand for a single eye part without "
                                "its own iris; give each eye part its own \"iris\"")
        iris_doc = e.get("iris", doc.get("iris"))
        f = f"{field}.iris"
        if iris_doc is not None:
            iris_doc = _obj(iris_doc, f, ("image", "centers", "range", "clip", "over"))
        iris_files = src.discover(name)
        iris_rel = _file(iris_doc["image"], f"{f}.image") if iris_doc and "image" in iris_doc else \
            iris_files.get("iris")
        if iris_doc is not None or iris_rel:
            iris_doc = iris_doc or {}
            if not iris_rel:
                raise ImportFailure(f"RECTS.json: {f}: no iris image ({name}_iris.png or {f}.image)")
            iris_img, layer_centres = iris_image(src.load(iris_rel, f"{f}.image"), rect, size,
                                                 f"{src.full(iris_rel)} ({f}.image)")
            iris: dict[str, Any] = {"image": b.add(f"{out_dir}iris.png", iris_img)}
            for key in ("clip", "over"):
                disc = {k[len(key) + 1:]: v for k, v in iris_files.items() if k.startswith(key + "_")}
                if key in iris_files:
                    disc.setdefault("open", iris_files[key])
                given = iris_doc.get(key)
                maps = _files({"open": given} if isinstance(given, str) else given, f"{f}.{key}", disc)
                for state, rel in sorted(maps.items()):
                    if state not in states:
                        raise ImportFailure(f"{src.full(rel)} ({f}.{key}): {state!r} is not an eye state of {name}")
                    img = b.fit(src.load(rel, f"{f}.{key}.{state}"), rect, f"{f}.{key}.{state}", rel)
                    if key == "clip":
                        img = mask_from_rgba(img)
                    iris.setdefault(key, {})[state] = b.add(f"{out_dir}{key}_{state}.png", img)
            if "centers" in iris_doc and "range" in iris_doc:
                iris["centers"], iris["range"] = iris_doc["centers"], iris_doc["range"]
            else:
                clip_rel = iris.get("clip", {}).get("open")
                clip = b.files[clip_rel] if clip_rel else cut["open"][..., 3]
                centers, rng = derive_iris(clip, rect, iris_img)
                if len(layer_centres) == len(centers):
                    centers = layer_centres  # one drawn iris per eye opening: where the artist put them
                iris["centers"] = iris_doc.get("centers", centers)
                iris["range"] = iris_doc.get("range", rng)
            part["iris"] = {k: iris[k] for k in ("image", "centers", "range", "clip", "over") if k in iris}
        eye_parts.append(part)
    if not eyes_list or not eye_parts:
        raise ImportFailure("RECTS.json: eyes: missing")

    # ---- mouth, brows, overlays
    m = _obj(doc.get("mouth", {}), "mouth", ("rect", "shapes"))
    shapes = _files(m.get("shapes"), "mouth.shapes", src.discover("mouth"))
    missing = [s for s in ("X", "A", "I", "U", "E", "O") if s not in shapes]
    if missing:
        raise ImportFailure(f"{sprites}: missing mouth sprites: {', '.join(f'mouth_{s}.png' for s in missing)} "
                            f"(or mouth/<shape>.png)")
    mouth_rect = b.part_rect(m.get("rect"), "mouth.rect", shapes)
    mouth = {"rect": mouth_rect, "shapes": {}}
    for shape, rel in sorted(shapes.items()):
        img = b.fit(src.load(rel, f"mouth.shapes.{shape}"), mouth_rect, f"mouth.shapes.{shape}", rel)
        mouth["shapes"][shape] = b.add(f"mouth/{shape}.png", img)
    parts: dict[str, Any] = {"eyes": eye_parts if multi else eye_parts[0], "mouth": mouth}

    bd = _obj(doc.get("brows", {}), "brows", ("rect", "states"))
    brow_files = _files(bd.get("states"), "brows.states", src.discover("brows"))
    if brow_files:
        rect = b.part_rect(bd.get("rect"), "brows.rect", brow_files)
        parts["brows"] = {"rect": rect, "states": {}}
        for state, rel in sorted(brow_files.items()):
            img = b.fit(src.load(rel, f"brows.states.{state}"), rect, f"brows.states.{state}", rel)
            parts["brows"]["states"][state] = b.add(f"brows/{state}.png", img)
    elif "brows" in doc:
        raise ImportFailure(f"{sprites}: RECTS.json has brows but no brows_<state>.png sprites were found")

    od = doc.get("overlays", {})
    if not isinstance(od, dict):
        raise ImportFailure(f"RECTS.json: overlays: expected an object {{name: {{rect, image}}}}, got {_show(od)}")
    od = {k: v for k, v in od.items() if not _is_extension_key(k)}
    for name in od:
        if not NAME_RE.match(name):
            raise ImportFailure(f"RECTS.json: overlays: expected names matching {NAME_RE.pattern}, got {name!r}")
    found = src.discover("overlay", folder="overlays")
    overlays = {}
    for name in sorted(set(found) | set(od)):
        o = _obj(od.get(name, {}), f"overlays.{name}", ("rect", "image"))
        rel = _file(o["image"], f"overlays.{name}.image") if "image" in o else found.get(name)
        if not rel:
            raise ImportFailure(f"{sprites}: overlay {name!r} has no image (overlay_{name}.png or "
                                f"overlays.{name}.image)")
        rect = b.part_rect(o.get("rect"), f"overlays.{name}.rect", {name: rel})
        img = b.fit(src.load(rel, f"overlays.{name}"), rect, f"overlays.{name}", rel)
        overlays[name] = {"rect": rect, "image": b.add(f"overlays/{name}.png", img)}
    if overlays:
        parts["overlays"] = overlays

    # ---- variants: the default (--base) first, then RECTS.json's other entries
    vdoc = doc.get("variants", [])
    if not isinstance(vdoc, list):
        raise ImportFailure(f"RECTS.json: variants: expected a list, got {_show(vdoc)}")
    default = {"id": "base", "label": "Default"}
    first = 0                     # index in RECTS.json's list of the first additional variant
    if vdoc and isinstance(vdoc[0], dict) and "base" not in vdoc[0]:
        default.update(_obj(vdoc[0], "variants[0] (the default variant: --base)", ("id", "label", "background")))
        first = 1
    variants = [{**default, "base": b.add("base.png", base_img)}]
    rects_dir = os.path.dirname(os.path.abspath(rects))
    for i, v in enumerate(vdoc[first:], first):
        f = f"variants[{i}]"
        v = _obj(v, f, ("id", "label", "base", "background", "parts"))
        if "base" not in v or "id" not in v:
            raise ImportFailure(f"RECTS.json: {f}: needs an id and a base (only the first entry may omit base)")
        vid = v["id"]
        if not isinstance(vid, str) or not VARIANT_RE.match(vid):
            raise ImportFailure(f"RECTS.json: {f}.id: expected a variant id ({VARIANT_RE.pattern}), got "
                                f"{json.dumps(vid)}")
        vbase = os.path.join(rects_dir, _file(v["base"], f"{f}.base"))
        if not os.path.isfile(vbase):
            vbase = src.full(v["base"])
        img = src.load(vbase, f"{f}.base")
        if (img.shape[1], img.shape[0]) != size:
            raise ImportFailure(f"{vbase} ({f}.base): image is {img.shape[1]}x{img.shape[0]}, expected "
                                f"{size[0]}x{size[1]} (the canvas)")
        entry = {k: v[k] for k in ("id", "label", "background") if k in v}
        entry["base"] = b.add(f"variants/{vid}/base.png", img)
        entry_parts = _variant_overrides(b, src, v.get("parts", {}), vid, parts, eye_parts, f)
        if entry_parts:
            entry["parts"] = entry_parts
        variants.append(entry)
    pack["variants"] = variants
    pack["parts"] = parts

    # ---- rig, expressions, idle
    rig_doc = derive_rig(size, [p["rect"] for p in eye_parts], mouth_rect)
    for extra, what in ((doc.get("rig"), "RECTS.json: rig"), (_read_json(rig, "--rig") if rig else None, "--rig")):
        if extra is not None:
            if not isinstance(extra, dict):
                raise ImportFailure(f"{what}: expected an object, got {_show(extra)}")
            rig_doc = _merge(rig_doc, extra)
    # The loader validates the rig; only what the importer itself reads is checked here.
    for key in ("regions", "deformers"):
        if not isinstance(rig_doc.get(key, {}), dict):
            raise ImportFailure(f"rig.{key} (RECTS.json or --rig): expected an object {{name: ...}}, got "
                                f"{_show(rig_doc[key])}")
    for name, region in rig_doc["regions"].items():
        if name not in REGION_NAMES and not _is_extension_key(name):
            raise ImportFailure(f"rig.regions (RECTS.json or --rig): expected region names {', '.join(REGION_NAMES)}, "
                                f"got {name!r}")
        if isinstance(region, dict) and "mask" in region:
            rel = _file(region["mask"], f"rig.regions.{name}.mask")
            img = src.load(rel, f"rig.regions.{name}.mask")
            if (img.shape[1], img.shape[0]) != size:
                raise ImportFailure(f"{src.full(rel)} (rig.regions.{name}.mask): image is {img.shape[1]}x"
                                    f"{img.shape[0]}, expected {size[0]}x{size[1]} (the canvas)")
            region["mask"] = b.add(f"masks/{name}.png", mask_from_rgba(img))
    pack["rig"] = rig_doc
    if "expressions" in doc:
        pack["expressions"] = doc["expressions"]
    else:
        pack["expressions"] = derive_expressions(
            set(eye_parts[0]["states"]), set(mouth["shapes"]), set(parts.get("brows", {}).get("states", {})),
            set(overlays), set(rig_doc.get("deformers", {})), any("iris" in p for p in eye_parts))
    if "idle" in doc:
        pack["idle"] = doc["idle"]
    if "poster" in doc:   # {"crop": [x, y, w, h]} or just [x, y, w, h]: the framing (checked by load_pack)
        pack["poster"] = {"crop": doc["poster"]} if isinstance(doc["poster"], list) else doc["poster"]
    return _write(b, pack, out, force, preview)


def _variant_overrides(b: _Builder, src: _Sources, given: Any, vid: str, parts: dict, eye_parts: list,
                       field: str) -> dict:
    """A variant's sprite overrides: explicit `parts` in its RECTS.json entry plus files found by the usual names
    under SPRITE_DIR/variants/<id>/. Only names the default variant has may be overridden; rects stay the same."""
    given = _obj(given, f"{field}.parts", ("eyes", "mouth", "brows", "overlays"))
    sub = f"variants/{vid}/"
    out: dict[str, Any] = {}
    for key in ("brows", "overlays"):
        if key in given and key not in parts:
            raise ImportFailure(f"RECTS.json: {field}.parts.{key}: the default variant has no {key} to override")

    def take(rel: str, rect: list[int], f: str, out_rel: str, as_mask: bool = False) -> str:
        img = b.fit(src.load(rel, f), rect, f, rel)
        return b.add(f"{sub}{out_rel}", mask_from_rgba(img) if as_mask else img)

    eyes_given = given.get("eyes", [])
    eyes_given = eyes_given if isinstance(eyes_given, list) else [eyes_given]
    names = [p["name"] for p in eye_parts]
    for i, e in enumerate(eyes_given):  # an entry selects its eye part by name, else by position
        _obj(e, f"{field}.parts.eyes[{i}]", ("name", "states", "iris"))
        if "name" in e and e["name"] not in names:
            raise ImportFailure(f"RECTS.json: {field}.parts.eyes[{i}].name: expected an eye part name "
                                f"({', '.join(names)}), got {_show(e['name'])}")
        if "name" not in e and i >= len(names):
            raise ImportFailure(f"RECTS.json: {field}.parts.eyes: more entries than eye parts ({len(names)})")
    eye_out = []
    for i, part in enumerate(eye_parts):
        name = part["name"]
        g = next((e for e in eyes_given if e.get("name") == name), None)
        if g is None and i < len(eyes_given) and "name" not in eyes_given[i]:
            g = eyes_given[i]
        g = g or {}
        disc = src.discover(name, sub, RESERVED_EYE_NAMES)
        files = _files(g.get("states"), f"{field}.parts.eyes[{i}].states", {k: v for k, v in disc.items()
                                                                          if k in part["states"]})
        entry: dict[str, Any] = {}
        for state, rel in sorted(files.items()):
            if state not in part["states"]:
                raise ImportFailure(f"{src.full(rel)} ({field}): eye state {state!r} is not in the default variant")
            entry.setdefault("states", {})[state] = take(rel, part["rect"], f"{field}.eyes.{state}",
                                                         part["states"][state])
        if "iris" in g and "iris" not in part:
            raise ImportFailure(f"RECTS.json: {field}.parts.eyes[{i}].iris: eye part {name!r} has no iris to override")
        if "iris" in part:
            iris_disc = src.discover(name, sub)
            ig = _obj(g.get("iris", {}), f"{field}.parts.eyes[{i}].iris", ("image", "clip", "over"))
            rel = _file(ig["image"], f"{field}.parts.eyes[{i}].iris.image") if "image" in ig else \
                iris_disc.get("iris")
            if rel:
                img, _ = iris_image(src.load(rel, f"{field}.iris.image"), part["rect"], b.size,
                                    f"{src.full(rel)} ({field}.iris.image)")
                entry.setdefault("iris", {})["image"] = b.add(f"{sub}{part['iris']['image']}", img)
            for key in ("clip", "over"):
                disc_k = {k[len(key) + 1:]: v for k, v in iris_disc.items() if k.startswith(key + "_")}
                if key in iris_disc:
                    disc_k.setdefault("open", iris_disc[key])
                gk = ig.get(key)
                for state, r in sorted(_files({"open": gk} if isinstance(gk, str) else gk, f"{field}.iris.{key}",
                                              disc_k).items()):
                    if state not in part["iris"].get(key, {}):
                        raise ImportFailure(f"{src.full(r)} ({field}): the default variant has no iris {key} for "
                                            f"{state!r}")
                    entry.setdefault("iris", {}).setdefault(key, {})[state] = take(
                        r, part["rect"], f"{field}.iris.{key}.{state}", part["iris"][key][state], key == "clip")
        if entry:
            entry["name"] = name
            eye_out.append(entry)
    if eye_out:
        out["eyes"] = eye_out
    for key, inner, prefix in (("mouth", "shapes", "mouth"), ("brows", "states", "brows")):
        if key not in parts:
            continue
        g = _obj(given.get(key, {}), f"{field}.parts.{key}", (inner,))
        disc = {k: v for k, v in src.discover(prefix, sub).items() if k in parts[key][inner]}
        for name, rel in sorted(_files(g.get(inner), f"{field}.parts.{key}.{inner}", disc).items()):
            if name not in parts[key][inner]:
                raise ImportFailure(f"{src.full(rel)} ({field}): {key} {name!r} is not in the default variant")
            out.setdefault(key, {inner: {}})[inner][name] = take(rel, parts[key]["rect"], f"{field}.{key}.{name}",
                                                                 parts[key][inner][name])
    og = given.get("overlays", {})
    if not isinstance(og, dict):
        raise ImportFailure(f"RECTS.json: {field}.parts.overlays: expected an object {{name: {{image}}}}, got "
                            f"{_show(og)}")
    og = {k: v for k, v in og.items() if not _is_extension_key(k)}
    disc = {k: v for k, v in src.discover("overlay", sub, folder="overlays").items()
            if k in parts.get("overlays", {})}
    for name in sorted(set(disc) | set(og)):
        if name not in parts.get("overlays", {}):
            raise ImportFailure(f"RECTS.json: {field}.parts.overlays.{name}: not an overlay of the default variant")
        o = _obj(og.get(name, {}), f"{field}.parts.overlays.{name}", ("image",))
        if "image" not in o and name not in disc:
            raise ImportFailure(f"RECTS.json: {field}.parts.overlays.{name}: no image (give \"image\" or put "
                                f"overlay_{name}.png in {src.full(sub)})")
        rel = _file(o["image"], f"{field}.parts.overlays.{name}.image") if "image" in o else disc[name]
        ov = parts["overlays"][name]
        out.setdefault("overlays", {})[name] = {"image": take(rel, ov["rect"], f"{field}.overlays.{name}",
                                                              ov["image"])}
    return out


def _encode(img: np.ndarray) -> bytes:
    if img.ndim == 3:
        img = cv2.cvtColor(img, cv2.COLOR_RGBA2BGRA)
    ok, data = cv2.imencode(".png", img, [cv2.IMWRITE_PNG_COMPRESSION, 9])
    if not ok:
        raise ImportFailure("cannot encode PNG")
    return data.tobytes()


def _write(b: _Builder, pack: dict, out: str, force: bool, preview: str | None) -> Pack:
    """Writes into a temporary sibling directory, validates it with load_pack, writes the preview (if asked), then
    swaps the pack into place: any failure before the swap leaves `out` exactly as it was."""
    out = os.path.abspath(out)
    parent = os.path.dirname(out)
    tmp = os.path.join(parent, f".{os.path.basename(out)}.tmp-{os.getpid()}")
    try:
        if os.path.exists(out):
            if not os.path.isdir(out):
                raise ImportFailure(f"{out}: exists and is not a directory")
            if os.listdir(out):
                if not force:
                    raise ImportFailure(f"{out}: exists and is not empty (use --force to replace it)")
                if not os.path.isfile(os.path.join(out, "pack.json")):
                    raise ImportFailure(f"{out}: --force only replaces a pack directory (no pack.json there)")
        os.makedirs(parent, exist_ok=True)
        shutil.rmtree(tmp, ignore_errors=True)
        hashes = {}
        for rel, img in sorted(b.files.items()):
            data = _encode(img)
            os.makedirs(os.path.dirname(os.path.join(tmp, *rel.split("/"))), exist_ok=True)
            with open(os.path.join(tmp, *rel.split("/")), "wb") as fh:
                fh.write(data)
            hashes[rel] = hashlib.sha256(data).hexdigest()
        text = dump_json(pack).encode("utf-8")
        with open(os.path.join(tmp, "pack.json"), "wb") as fh:
            fh.write(text)
        hashes["pack.json"] = hashlib.sha256(text).hexdigest()
        with open(os.path.join(tmp, SUMS_FILE), "w", encoding="utf-8") as fh:
            fh.write(sha256_listing(hashes))
        try:
            built = load_pack(tmp)
        except PackError as e:
            raise ImportFailure(f"the built pack is invalid: {e}") from None
        if preview:
            write_preview(built, preview)
        if os.path.isdir(out) and not os.listdir(out):
            os.rmdir(out)
        if os.path.exists(out):
            old = os.path.join(parent, f".{os.path.basename(out)}.old-{os.getpid()}")
            os.rename(out, old)
            try:
                os.rename(tmp, out)
            except OSError:
                os.rename(old, out)  # put the previous pack back
                raise
            shutil.rmtree(old, ignore_errors=True)
        else:
            os.rename(tmp, out)
    except OSError as e:
        where = e.filename or out
        raise ImportFailure(f"{where}: cannot write the pack ({e.strerror or e})") from None
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    return load_pack(out)


# ------------------------------------------------------------------------------------------------------- preview

TILE = 200
LABEL_H = 18


def _tile(img: np.ndarray, label: str, nearest: bool = False) -> tuple[np.ndarray, str]:
    """Scales an RGB image to fit a TILE x TILE box (nearest-neighbour when enlarging small sprites)."""
    h, w = img.shape[:2]
    s = min(TILE / w, TILE / h)
    interp = cv2.INTER_NEAREST if nearest and s > 1 else cv2.INTER_AREA
    return cv2.resize(img, (max(1, round(w * s)), max(1, round(h * s))), interpolation=interp), label


def _sheet(rows: list[list[tuple[np.ndarray, str]]]) -> np.ndarray:
    """Lays tiles out in rows of TILE-wide cells; each row is as tall as its tallest tile, plus a label line."""
    width = max(len(row) for row in rows) * TILE
    lines = []
    for row in rows:
        height = max(img.shape[0] for img, _ in row)
        line = np.full((height + LABEL_H, width, 3), 48, np.uint8)
        for i, (img, label) in enumerate(row):
            y0, x0 = (height - img.shape[0]) // 2, i * TILE + (TILE - img.shape[1]) // 2
            line[y0:y0 + img.shape[0], x0:x0 + img.shape[1]] = img
            cv2.putText(line, label[:28], (i * TILE + 4, height + 13), cv2.FONT_HERSHEY_SIMPLEX, 0.4,
                        (230, 230, 230), 1, cv2.LINE_AA)
        lines.append(line)
    return np.vstack(lines)


def _crop(img: np.ndarray, rect: list[int], margin: int) -> np.ndarray:
    x, y, w, h = rect
    H, W = img.shape[:2]
    return img[max(0, y - margin):min(H, y + h + margin), max(0, x - margin):min(W, x + w + margin)]


def _rig_view(pack: Pack, frame: np.ndarray) -> np.ndarray:
    """The rest frame tinted by the rig regions (head red, face green, body blue, hair yellow), with the neck pivot,
    the pin margin and the deformer circles drawn on top."""
    from rig2d.render import region_weight
    h, w = frame.shape[:2]
    ys, xs = np.mgrid[0:h, 0:w].astype(np.float64)
    out = frame[..., :3].astype(np.float32) * 0.55
    tints = {"head": (255, 60, 60), "face": (60, 255, 60), "body": (70, 110, 255), "hair": (255, 230, 40)}
    for name, region in pack.rig["regions"].items():
        wgt = region_weight(region, xs, ys, pack).astype(np.float32)[..., None] * 0.35
        out = out * (1 - wgt) + np.float32(tints[name]) * wgt
    out = np.clip(out, 0, 255).astype(np.uint8)
    pm = int(round(pack.rig["pin_margin"]))
    cv2.rectangle(out, (pm, pm), (w - 1 - pm, h - 1 - pm), (255, 255, 255), 1)
    nx, ny = (int(round(v)) for v in pack.rig["neck"])
    cv2.drawMarker(out, (nx, ny), (255, 255, 255), cv2.MARKER_CROSS, 14, 2)
    for points in pack.rig["deformers"].values():
        for p in points:
            (ax, ay), r = p["at"], p["radius"]
            cv2.circle(out, (int(round(ax)), int(round(ay))), int(round(r)), (255, 0, 255), 1, cv2.LINE_AA)
            tip = (int(round(ax + 4 * p["move"][0])), int(round(ay + 4 * p["move"][1])))
            cv2.arrowedLine(out, (int(round(ax)), int(round(ay))), tip, (255, 0, 255), 1, cv2.LINE_AA)
    return out


def contact_sheet(pack: Pack) -> np.ndarray:
    """RGB contact sheet: each variant's rest frame and the rig view; every eye state, mouth shape, brow state and
    overlay rendered in place and cropped around its rect (mouths enlarged with nearest-neighbour)."""
    from rig2d.render import Renderer
    from rig2d.state import FrameState
    r = Renderer(pack)
    rows = [[_tile(r.rest_frame(i)[..., :3], f"variant {v['id']}") for i, v in enumerate(pack.variants)]]
    rows[0].append(_tile(_rig_view(pack, r.rest_frame(0)), "rig regions"))
    parts = pack.spec["parts"]
    eye_rect = [min(e["rect"][0] for e in parts["eyes"]), min(e["rect"][1] for e in parts["eyes"]),
                max(e["rect"][0] + e["rect"][2] for e in parts["eyes"]), max(e["rect"][1] + e["rect"][3]
                                                                            for e in parts["eyes"])]
    eye_rect[2:] = [eye_rect[2] - eye_rect[0], eye_rect[3] - eye_rect[1]]
    row = []
    for state in sorted(pack.eye_states, key=lambda s: (s not in ("open", "half", "closed"), s)):
        closure = {"half": 0.5, "closed": 1.0}.get(state, 0.0)
        img = r.render(FrameState(eyes=closure, eye_open_state=state))
        row.append(_tile(_crop(img[..., :3], eye_rect, 8), f"eyes {state}"))
    if pack.has_iris:
        for gaze in ((-1.0, 0.0), (1.0, 0.0), (0.0, -1.0), (0.0, 1.0)):
            img = r.render(FrameState(gaze=gaze))
            row.append(_tile(_crop(img[..., :3], eye_rect, 8), f"gaze {gaze[0]:+.0f},{gaze[1]:+.0f}"))
    rows.append(row)
    mrect = parts["mouth"]["rect"]
    order = ["X", "A", "I", "U", "E", "O"] + sorted(s for s in pack.mouth_shapes if s not in "XAIUEO")
    rows.append([_tile(_crop(r.render(FrameState(mouth=s))[..., :3], mrect, 6), f"mouth {s}", nearest=True)
                 for s in order])
    row = []
    if parts["brows"]:
        for state in sorted(pack.brow_states):
            row.append(_tile(_crop(r.render(FrameState(brows=state))[..., :3], parts["brows"]["rect"], 8),
                             f"brows {state}"))
    for name, o in parts["overlays"].items():
        row.append(_tile(_crop(r.render(FrameState(overlays={name: 1.0}))[..., :3], o["rect"], 8),
                         f"overlay {name}"))
    for name, look in pack.expressions.items():
        st = FrameState(eye_open_state=look.get("eyes", "open"), mouth=look.get("mouth_rest", "X"),
                        brows=look.get("brows", ""), overlays=dict(look.get("overlays", {})),
                        deform=dict(look.get("deform", {})), gaze=tuple(look.get("gaze", (0.0, 0.0))))
        row.append(_tile(r.render(st)[..., :3], f"look {name}"))
    if row:
        rows.append(row)
    return _sheet(rows)


def check_preview_path(path: str) -> None:
    """Fails early (before anything is built or written) unless `path` can take the preview: a .png name that is not
    a directory, under a directory that exists or can be created (the nearest existing ancestor is a writable
    directory)."""
    full = os.path.abspath(path)
    if not full.lower().endswith(".png"):
        raise ImportFailure(f"{path}: --preview needs a .png file name")
    if os.path.isdir(full):
        raise ImportFailure(f"{path}: --preview names a directory, not a .png file")
    ancestor = os.path.dirname(full)
    while not os.path.exists(ancestor):
        ancestor = os.path.dirname(ancestor)
    if not os.path.isdir(ancestor):
        raise ImportFailure(f"{path}: cannot write the preview ({ancestor} is not a directory)")
    if not os.access(ancestor, os.W_OK):
        raise ImportFailure(f"{path}: cannot write the preview ({ancestor} is not writable)")


def write_preview(pack: Pack, path: str) -> None:
    """Renders the contact sheet and writes it as PNG; any failure is an ImportFailure."""
    check_preview_path(path)
    sheet = contact_sheet(pack)
    try:
        ok, data = cv2.imencode(".png", cv2.cvtColor(sheet, cv2.COLOR_RGB2BGR))
    except cv2.error as e:
        raise ImportFailure(f"{path}: cannot encode the preview ({' '.join(str(e).split())[:120]})") from None
    if not ok:
        raise ImportFailure(f"{path}: cannot encode the preview")
    try:
        os.makedirs(os.path.dirname(os.path.abspath(path)), exist_ok=True)
        with open(path, "wb") as fh:
            fh.write(data.tobytes())
    except OSError as e:
        raise ImportFailure(f"{path}: cannot write the preview ({e.strerror or e})") from None


# ---------------------------------------------------------------------------------------------------------- main

def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="python -m rig2d.importer",
                                 description="Build a rig2d character pack from PNGs, or check one.")
    ap.add_argument("--check", metavar="PACK_DIR", help="validate an existing pack and exit")
    ap.add_argument("--base", help="the default variant's base image (canvas size)")
    ap.add_argument("--sprites", metavar="SPRITE_DIR", help="directory with the sprite PNGs")
    ap.add_argument("--rects", metavar="RECTS.json", help="layout (and optional pack.json sections)")
    ap.add_argument("--out", metavar="PACK_DIR", help="output pack directory")
    ap.add_argument("--id", help="pack id (overrides RECTS.json id)")
    ap.add_argument("--label", help="pack label (overrides RECTS.json label)")
    ap.add_argument("--rig", metavar="RIG.json", help="rig overrides merged over the derived rig")
    ap.add_argument("--preview", metavar="SHEET.png", help="also write a contact sheet for checking the layout")
    ap.add_argument("--force", action="store_true", help="replace an existing pack directory")
    args = ap.parse_args(argv)
    build_args = (args.base, args.sprites, args.rects, args.out)
    try:
        if args.check:
            if any(build_args) or args.id or args.label or args.rig or args.force:
                raise ImportFailure("--check takes only PACK_DIR (and optionally --preview)")
            if args.preview:
                check_preview_path(args.preview)
            pack = load_pack(args.check)
            if args.preview:
                write_preview(pack, args.preview)
            verb = "ok"
        else:
            if not all(build_args):
                raise ImportFailure("building needs --base, --sprites, --rects and --out (or use --check PACK_DIR)")
            pack = build(*build_args, pack_id=args.id, label=args.label, rig=args.rig, preview=args.preview,
                         force=args.force)
            verb = f"wrote {args.out}:"
    except (ImportFailure, PackError) as e:
        print(f"error: {' '.join(str(e).split())}", file=sys.stderr)
        return 1
    except Exception as e:  # a bug, not bad input: still one line and status 1, as documented
        print(f"error: internal: {type(e).__name__}: {' '.join(str(e).split())[:300]}", file=sys.stderr)
        return 1
    print(f"{verb} {pack.id} {pack.size[0]}x{pack.size[1]} variants={','.join(v['id'] for v in pack.variants)} "
          f"eyes={','.join(sorted(pack.eye_states))} mouth={','.join(sorted(pack.mouth_shapes))} "
          f"iris={'yes' if pack.has_iris else 'no'} sha256={pack.sha256}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
