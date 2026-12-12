"""Character pack format v1: loading and validation (docs/PACK_FORMAT.md is the user-facing reference).

A pack is a directory holding `pack.json` and PNG images. `load_pack(dir)` reads and validates everything up front
(structure, references, image sizes, SHA256SUMS when present) and returns an immutable `Pack`, so a pack that loads
never fails later while a session is running. Every problem raises `PackError` with one precise message that names the
file, the field and what was expected versus what was found, because the people reading these errors are artists
iterating on a pack, not the authors of this module.

The `Pack` is shared read-only between sessions and threads: images are stored as non-writeable numpy arrays, the
name sets are frozensets, and derived data (the renderer's compiled sprites and warp bases) is cached on the pack
under a lock (`Pack.cached`).
"""
from __future__ import annotations

import copy
import hashlib
import json
import math
import os
import re
import threading
from typing import Any, Callable

import cv2
import numpy as np

FORMAT = "rig2d-pack"
VERSION = 1

ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")      # pack id (the service's default avatar_id)
VARIANT_RE = re.compile(r"^[a-z0-9][a-z0-9_-]{0,31}$")          # variant ids
NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$")       # eye part / state / shape / overlay / deformer names
REQUIRED_EYE_STATES = ("open", "half", "closed")
REQUIRED_MOUTH_SHAPES = ("X", "A", "I", "U", "E", "O")
REGION_NAMES = ("head", "face", "body", "hair")
LOOK_KEYS = ("eyes", "mouth_rest", "brows", "overlays", "deform", "gaze")
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"
SUMS_FILE = "SHA256SUMS"
# Largest canvas side a pack may have. The service draws a working copy at its output size (rig2d.scale), so a large
# source canvas costs memory and import time, not per-frame CPU.
MAX_SIDE = 4096

# Rig defaults are given for a 512x512 canvas and scale with min(W, H) / 512 (see _resolve_rig).
DEFAULT_PIN_MARGIN = 16
DEFAULT_TURN_PX = 3.0
DEFAULT_FACE_TURN_PX = 7.0
DEFAULT_BREATH_AMP_PX = 1.6
# Derivation of the face and body regions from the head region (calibrated on the reference 512x512 layout, where
# head ellipse [253, 230, 175, 165] / feather 45 gives face [253, 240, 120, 100] / 35 and body rect y 380 / feather 60).
FACE_SCALE_X, FACE_SCALE_Y, FACE_DROP, FACE_FEATHER = 0.69, 0.6, 0.06, 0.78
BODY_OVERLAP, BODY_FEATHER = 0.045, 1.33


class PackError(ValueError):
    """A pack directory is missing, malformed or inconsistent. The message is one line naming file and field."""


def _is_extension_key(key: str) -> bool:
    """Keys starting with "_" or "x-" are comments/extensions: accepted anywhere and ignored."""
    return key.startswith("_") or key.startswith("x-")


def _show(value: Any) -> str:
    """Short JSON rendering of a bad value for an error message."""
    try:
        text = json.dumps(value, ensure_ascii=False)
    except (TypeError, ValueError):
        text = repr(value)
    return text if len(text) <= 80 else text[:77] + "..."


def _fail(field: str, expected: str, got: Any) -> None:
    raise PackError(f"pack.json: {field}: expected {expected}, got {_show(got)}")


def _is_number(v: Any) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool) and math.isfinite(v)


def _obj(v: Any, field: str, required: tuple[str, ...] = (), optional: tuple[str, ...] = ()) -> dict:
    """Validates a JSON object with a fixed key set (unknown keys are errors so typos do not pass silently)."""
    if not isinstance(v, dict):
        _fail(field, "an object", v)
    allowed = set(required) | set(optional)
    for key in v:
        if not isinstance(key, str) or (key not in allowed and not _is_extension_key(key)):
            _fail(field, f"only the keys {sorted(allowed)}", key)
    for key in required:
        if key not in v:
            raise PackError(f"pack.json: {field}: missing required key {key!r}")
    return {k: val for k, val in v.items() if not _is_extension_key(k)}


def _num(v: Any, field: str, lo: float = -math.inf, hi: float = math.inf, what: str = "a number") -> float:
    if not _is_number(v) or not lo <= v <= hi:
        rng = "" if (lo, hi) == (-math.inf, math.inf) else f" in [{lo:g}, {hi:g}]"
        _fail(field, what + rng, v)
    return float(v)


def _int(v: Any, field: str, lo: int, hi: int) -> int:
    if isinstance(v, bool) or not isinstance(v, int) or not lo <= v <= hi:
        _fail(field, f"an integer in [{lo}, {hi}]", v)
    return int(v)


def _str(v: Any, field: str, pattern: re.Pattern | None = None, what: str = "a string") -> str:
    if not isinstance(v, str) or (pattern is not None and not pattern.match(v)) or (pattern is None and not v):
        _fail(field, what if pattern is None else f"{what} matching {pattern.pattern}", v)
    return v


def _numbers(v: Any, field: str, n: int, what: str) -> list[float]:
    if not isinstance(v, list) or len(v) != n or not all(_is_number(x) for x in v):
        _fail(field, what, v)
    return [float(x) for x in v]


def _color(v: Any, field: str) -> list[int]:
    if not isinstance(v, list) or len(v) != 3 or not all(
            isinstance(c, int) and not isinstance(c, bool) and 0 <= c <= 255 for c in v):
        _fail(field, "[r, g, b] with integers 0..255", v)
    return [int(c) for c in v]


def _rect(v: Any, field: str, size: tuple[int, int]) -> list[int]:
    """[x, y, w, h] integers, w and h >= 1, fully inside the canvas."""
    w_canvas, h_canvas = size
    if not isinstance(v, list) or len(v) != 4 or not all(isinstance(c, int) and not isinstance(c, bool) for c in v):
        _fail(field, "[x, y, w, h] (integers)", v)
    x, y, w, h = v
    if w < 1 or h < 1 or x < 0 or y < 0 or x + w > w_canvas or y + h > h_canvas:
        _fail(field, f"[x, y, w, h] with w, h >= 1 inside the {w_canvas}x{h_canvas} canvas", v)
    return [x, y, w, h]


def _path(v: Any, field: str) -> str:
    """A pack-relative PNG path: forward slashes, no absolute paths, no '.'/'..'/empty segments."""
    if not isinstance(v, str) or not v:
        _fail(field, "a relative path to a .png file", v)
    parts = v.split("/")
    if ("\\" in v or v.startswith("/") or ":" in parts[0] or any(p in ("", ".", "..") for p in parts)
            or not v.lower().endswith(".png")):
        _fail(field, "a relative path to a .png file (forward slashes, no '..', no absolute path)", v)
    return v


def _named_files(v: Any, field: str, required: tuple[str, ...] = ()) -> dict[str, str]:
    """{name: path} maps (eye states, mouth shapes, brow states); `required` names must be present."""
    if not isinstance(v, dict) or not v:
        _fail(field, "a non-empty object {name: path}", v)
    out = {}
    for name, p in v.items():
        if _is_extension_key(name):
            continue
        _str(name, f"{field} key", NAME_RE, "a name")
        out[name] = _path(p, f"{field}.{name}")
    missing = [n for n in required if n not in out]
    if missing:
        raise PackError(f"pack.json: {field}: missing required {', '.join(missing)} (required: {', '.join(required)})")
    return out


def _state_files(v: Any, field: str, states: set[str]) -> dict[str, str]:
    """Iris clip/over: a path (meaning the "open" state) or {open-like eye state: path}. The iris is only drawn in
    open-like states, so "half" and "closed" (which are chosen by lid closure) cannot have one."""
    if isinstance(v, str):
        return {"open": _path(v, field)}
    out = _named_files(v, field)
    open_like = sorted(states - {"half", "closed"})
    for state in out:
        if state not in open_like:
            _fail(f"{field}.{state}", f"an open-like eye state of this part ({', '.join(open_like)}; the iris is "
                  f"never drawn in half/closed: paint it into those sprites)", state)
    return out


def mask_from_rgba(rgba: np.ndarray) -> np.ndarray:
    """Grayscale mask (uint8) of an image used as a mask/clip: luma x alpha, so white-on-black, white-on-transparent
    and plain gray images all mean what they look like."""
    luma = cv2.cvtColor(np.ascontiguousarray(rgba[..., :3]), cv2.COLOR_RGB2GRAY)
    return cv2.multiply(luma, rgba[..., 3], scale=1.0 / 255.0)


def decode_png(data: bytes, where: str) -> np.ndarray:
    """Decodes PNG bytes to RGBA uint8 (gray / gray+alpha / RGB / 16-bit accepted; missing alpha = 255).
    `where` names the file in error messages."""
    if not data.startswith(PNG_SIGNATURE):
        raise PackError(f"{where}: not a PNG file")
    img = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_UNCHANGED)
    if img is None or img.ndim not in (2, 3) or img.size == 0:
        raise PackError(f"{where}: cannot decode PNG")
    if img.dtype == np.uint16:
        img = ((img.astype(np.uint32) + 128) // 257).astype(np.uint8)
    elif img.dtype != np.uint8:
        raise PackError(f"{where}: unsupported PNG sample type {img.dtype}")
    if img.ndim == 2:
        img = cv2.cvtColor(img, cv2.COLOR_GRAY2RGBA)
    elif img.shape[2] == 3:
        img = cv2.cvtColor(img, cv2.COLOR_BGR2RGBA)
    elif img.shape[2] == 4:
        img = cv2.cvtColor(img, cv2.COLOR_BGRA2RGBA)
    else:
        raise PackError(f"{where}: unsupported PNG with {img.shape[2]} channels")
    return np.ascontiguousarray(img)


def sha256_listing(file_hashes: dict[str, str]) -> str:
    """The SHA256SUMS text for {relpath: sha256 hex}: `<hex>  <relpath>` lines sorted by path (sha256sum format).
    Pack.sha256 is the SHA-256 of exactly this text, so it identifies the pack's content, not its location."""
    return "".join(f"{file_hashes[p]}  {p}\n" for p in sorted(file_hashes))


def dump_json(value: Any, indent: int = 0) -> str:
    """pack.json-style JSON: objects indented, but any nested value whose compact form fits the line (rects,
    points, colours, small objects such as a region or a deformer point) is kept on one line for readability."""
    flat = json.dumps(value, ensure_ascii=False)
    if not isinstance(value, (dict, list)) or not value or (indent > 0 and len(flat) + 2 * indent <= 100):
        return flat
    pad = "  " * indent
    if isinstance(value, dict):
        items = [f"{json.dumps(k, ensure_ascii=False)}: {dump_json(v, indent + 1)}" for k, v in value.items()]
        opening, closing = "{", "}"
    else:
        items = [dump_json(v, indent + 1) for v in value]
        opening, closing = "[", "]"
    text = opening + "\n" + ",\n".join(f"{pad}  {item}" for item in items) + "\n" + pad + closing
    return text + ("\n" if indent == 0 else "")


class Pack:
    """A loaded, validated character pack. Read-only; safe to share between renderers and threads.

    Public attributes (the animator/service contract, DESIGN.md section 3):
      id, label            pack id (default avatar_id) and display label
      size                 (W, H) canvas size in pixels
      dir                  absolute path of the pack directory
      sha256               SHA-256 hex of the SHA256SUMS listing of pack.json + every referenced image
      variants             [{"id", "label"}] in pack order; index 0 is the default
      eye_states, mouth_shapes, brow_states, overlay_names, deformer_names   frozensets of names
      has_iris, has_hair   gaze support (any eye part has an iris) / rig has a "hair" region
      expressions          {name: look} as in pack.json (validated)
      idle                 animator idle overrides as in pack.json
      rig                  the rig with every default filled in
      poster_crop          [x, y, w, h]: the framing of the poster and the video (whole canvas by default)
    Also: `spec` (the whole normalised pack.json), `files` (referenced files, sorted), `image(path)`,
    `variant_index(id)`, `variant_parts(i)`, `cached(key, build)`.
    """

    def __init__(self, directory: str, spec: dict, images: dict[str, np.ndarray], sha256: str, files: tuple[str, ...]):
        self.dir = directory
        self.spec = spec
        self.sha256 = sha256
        self.files = files
        self._images = images
        self._cache: dict[str, Any] = {}
        self._cache_lock = threading.Lock()
        self.id: str = spec["id"]
        self.label: str = spec["label"]
        self.size: tuple[int, int] = (spec["size"][0], spec["size"][1])
        self.variants: list[dict] = [{"id": v["id"], "label": v["label"]} for v in spec["variants"]]
        parts = spec["parts"]
        self.eye_states = frozenset(parts["eyes"][0]["states"])
        self.mouth_shapes = frozenset(parts["mouth"]["shapes"])
        self.brow_states = frozenset(parts["brows"]["states"]) if parts.get("brows") else frozenset()
        self.overlay_names = frozenset(parts["overlays"])
        self.deformer_names = frozenset(spec["rig"]["deformers"])
        self.has_iris = any(e.get("iris") for e in parts["eyes"])
        self.has_hair = "hair" in spec["rig"]["regions"]
        self.expressions: dict = spec["expressions"]
        self.idle: dict = spec["idle"]
        self.rig: dict = spec["rig"]
        self.poster_crop: list[int] = spec["poster"]["crop"]

    def __repr__(self) -> str:
        return f"Pack(id={self.id!r}, size={self.size}, variants={[v['id'] for v in self.variants]})"

    def variant_index(self, variant_id: str) -> int:
        """Index of a variant by id, -1 when unknown."""
        for i, v in enumerate(self.variants):
            if v["id"] == variant_id:
                return i
        return -1

    def image(self, path: str) -> np.ndarray:
        """A referenced image as RGBA uint8 (read-only array)."""
        return self._images[path]

    def variant_parts(self, index: int) -> dict:
        """The normalised parts (eyes always a list) with variant `index`'s file overrides applied (a deep copy)."""
        variant = self.spec["variants"][index]
        parts = copy.deepcopy(self.spec["parts"])
        over = variant.get("parts", {})
        for i, eye_over in over.get("eyes", {}).items():
            eye = parts["eyes"][i]
            eye["states"].update(eye_over.get("states", {}))
            for key, value in eye_over.get("iris", {}).items():
                if key == "image":
                    eye["iris"]["image"] = value
                else:
                    eye["iris"][key].update(value)
        if "mouth" in over:
            parts["mouth"]["shapes"].update(over["mouth"]["shapes"])
        if "brows" in over:
            parts["brows"]["states"].update(over["brows"]["states"])
        for name, ov in over.get("overlays", {}).items():
            parts["overlays"][name]["image"] = ov["image"]
        return parts

    def cached(self, key: str, build: Callable[["Pack"], Any]) -> Any:
        """Per-pack memo for derived read-only data (built once, under a lock, shared by every user of the pack)."""
        with self._cache_lock:
            if key not in self._cache:
                self._cache[key] = build(self)
            return self._cache[key]


# --------------------------------------------------------------------------------------------------------- parsing

def _parse_eye_part(v: Any, field: str, index: int, size: tuple[int, int], used: set[str]) -> dict:
    e = _obj(v, field, required=("rect", "states"), optional=("name", "iris"))
    name = _str(e.get("name", "eyes" if index == 0 else f"eyes{index + 1}"), f"{field}.name", NAME_RE, "a name")
    if name in used:
        _fail(f"{field}.name", "a name not used by another eye part", name)
    used.add(name)
    rect = _rect(e["rect"], f"{field}.rect", size)
    states = _named_files(e["states"], f"{field}.states", REQUIRED_EYE_STATES)
    part = {"name": name, "rect": rect, "states": states, "iris": None}
    if "iris" in e:
        f = f"{field}.iris"
        iris = _obj(e["iris"], f, required=("image", "centers", "range"), optional=("clip", "over"))
        if not isinstance(iris["centers"], list) or not iris["centers"]:
            _fail(f"{f}.centers", "a non-empty list of [x, y] (one per eye in the rect)", iris["centers"])
        x, y, w, h = rect
        centers = []
        for i, c in enumerate(iris["centers"]):
            cx, cy = _numbers(c, f"{f}.centers[{i}]", 2, "[x, y] canvas coordinates")
            if not (x <= cx <= x + w and y <= cy <= y + h):
                _fail(f"{f}.centers[{i}]", f"a point inside the eye rect {rect}", c)
            centers.append([cx, cy])
        rng = _numbers(iris["range"], f"{f}.range", 2, "[rx, ry] (pixels, >= 0)")
        if min(rng) < 0:
            _fail(f"{f}.range", "[rx, ry] (pixels, >= 0)", iris["range"])
        part["iris"] = {
            "image": _path(iris["image"], f"{f}.image"), "centers": centers, "range": rng,
            "clip": _state_files(iris["clip"], f"{f}.clip", set(states)) if "clip" in iris else {},
            "over": _state_files(iris["over"], f"{f}.over", set(states)) if "over" in iris else {},
        }
    return part


def _parse_parts(v: Any, size: tuple[int, int]) -> dict:
    p = _obj(v, "parts", required=("eyes", "mouth"), optional=("brows", "overlays"))
    eyes_v = p["eyes"] if isinstance(p["eyes"], list) else [p["eyes"]]
    if not eyes_v:
        _fail("parts.eyes", "an eye part object or a non-empty list of them", p["eyes"])
    used: set[str] = set()
    eyes = [_parse_eye_part(e, f"parts.eyes[{i}]", i, size, used) for i, e in enumerate(eyes_v)]
    for i, e in enumerate(eyes[1:], 1):
        if set(e["states"]) != set(eyes[0]["states"]):
            _fail(f"parts.eyes[{i}].states", f"the same states as parts.eyes[0] ({sorted(eyes[0]['states'])})",
                  sorted(e["states"]))
    m = _obj(p["mouth"], "parts.mouth", required=("rect", "shapes"))
    mouth = {"rect": _rect(m["rect"], "parts.mouth.rect", size),
             "shapes": _named_files(m["shapes"], "parts.mouth.shapes", REQUIRED_MOUTH_SHAPES)}
    brows = None
    if "brows" in p:
        b = _obj(p["brows"], "parts.brows", required=("rect", "states"))
        brows = {"rect": _rect(b["rect"], "parts.brows.rect", size),
                 "states": _named_files(b["states"], "parts.brows.states")}
    overlays = {}
    ov = p.get("overlays", {})
    if not isinstance(ov, dict):
        _fail("parts.overlays", "an object {name: {rect, image}}", ov)
    for name, o in ov.items():
        if _is_extension_key(name):
            continue
        f = f"parts.overlays.{name}"
        _str(name, "parts.overlays key", NAME_RE, "a name")
        o = _obj(o, f, required=("rect", "image"))
        overlays[name] = {"rect": _rect(o["rect"], f"{f}.rect", size), "image": _path(o["image"], f"{f}.image")}
    return {"eyes": eyes, "mouth": mouth, "brows": brows, "overlays": overlays}


def _parse_overrides(v: Any, field: str, parts: dict) -> dict:
    """Per-variant sprite overrides: same shape as `parts` but only files, only for names the parts already have."""
    p = _obj(v, field, optional=("eyes", "mouth", "brows", "overlays"))
    out: dict = {}

    def files(src: Any, f: str, known: dict) -> dict:
        got = _named_files(src, f)
        for name in got:
            if name not in known:
                _fail(f"{f}.{name}", f"one of the names defined in parts ({', '.join(sorted(known))})", name)
        return got

    if "eyes" in p:
        eyes_v = p["eyes"] if isinstance(p["eyes"], list) else [p["eyes"]]
        out["eyes"] = {}
        names = [e["name"] for e in parts["eyes"]]
        for i, ev in enumerate(eyes_v):
            f = f"{field}.eyes[{i}]"
            e = _obj(ev, f, optional=("name", "states", "iris"))
            idx = i
            if "name" in e:
                if e["name"] not in names:
                    _fail(f"{f}.name", f"the name of an eye part ({', '.join(names)})", e["name"])
                idx = names.index(e["name"])
            elif i >= len(names):
                _fail(f, f"at most {len(names)} entries (one per eye part)", ev)
            eye = parts["eyes"][idx]
            entry: dict = {}
            if "states" in e:
                entry["states"] = files(e["states"], f"{f}.states", eye["states"])
            if "iris" in e:
                if not eye["iris"]:
                    _fail(f"{f}.iris", "no iris override (this eye part has no iris)", e["iris"])
                io = _obj(e["iris"], f"{f}.iris", optional=("image", "clip", "over"))
                ir: dict = {}
                if "image" in io:
                    ir["image"] = _path(io["image"], f"{f}.iris.image")
                for key in ("clip", "over"):
                    if key in io:
                        ir[key] = _state_files(io[key], f"{f}.iris.{key}", set(eye["states"]))
                        for state in ir[key]:
                            if state not in eye["iris"][key]:
                                _fail(f"{f}.iris.{key}.{state}", f"a state that parts gives an iris {key} for", state)
                entry["iris"] = ir
            out["eyes"][idx] = entry
    if "mouth" in p:
        m = _obj(p["mouth"], f"{field}.mouth", required=("shapes",))
        out["mouth"] = {"shapes": files(m["shapes"], f"{field}.mouth.shapes", parts["mouth"]["shapes"])}
    if "brows" in p:
        if not parts["brows"]:
            _fail(f"{field}.brows", "no brows override (parts has no brows)", p["brows"])
        b = _obj(p["brows"], f"{field}.brows", required=("states",))
        out["brows"] = {"states": files(b["states"], f"{field}.brows.states", parts["brows"]["states"])}
    if "overlays" in p:
        if not isinstance(p["overlays"], dict):
            _fail(f"{field}.overlays", "an object {name: {image}}", p["overlays"])
        out["overlays"] = {}
        for name, o in p["overlays"].items():
            if _is_extension_key(name):
                continue
            if name not in parts["overlays"]:
                _fail(f"{field}.overlays.{name}", f"an overlay defined in parts ({', '.join(parts['overlays'])})",
                      name)
            o = _obj(o, f"{field}.overlays.{name}", required=("image",))
            out["overlays"][name] = {"image": _path(o["image"], f"{field}.overlays.{name}.image")}
    return out


def _parse_variants(v: Any, parts: dict, background: list[int]) -> list[dict]:
    if not isinstance(v, list) or not v:
        _fail("variants", "a non-empty list of {id, label, base}", v)
    seen: set[str] = set()
    out = []
    for i, entry in enumerate(v):
        f = f"variants[{i}]"
        e = _obj(entry, f, required=("id", "base"), optional=("label", "background", "parts"))
        vid = _str(e["id"], f"{f}.id", VARIANT_RE, "a variant id")
        if vid in seen:
            _fail(f"{f}.id", "a unique variant id", vid)
        seen.add(vid)
        out.append({
            "id": vid,
            "label": _str(e.get("label", vid), f"{f}.label"),
            "base": _path(e["base"], f"{f}.base"),
            "background": _color(e["background"], f"{f}.background") if "background" in e else list(background),
            "parts": _parse_overrides(e["parts"], f"{f}.parts", parts) if "parts" in e else {},
        })
    return out


def _parse_region(v: Any, field: str) -> dict:
    r = _obj(v, field, optional=("ellipse", "rect", "mask", "feather"))
    shapes = [k for k in ("ellipse", "rect", "mask") if k in r]
    if len(shapes) != 1:
        _fail(field, 'exactly one of "ellipse", "rect", "mask"', v)
    if "mask" in r:
        if "feather" in r:
            _fail(f"{field}.feather", "no feather with a mask (paint the falloff into the mask)", r["feather"])
        return {"mask": _path(r["mask"], f"{field}.mask")}
    if "ellipse" in r:
        cx, cy, rx, ry = _numbers(r["ellipse"], f"{field}.ellipse", 4, "[cx, cy, rx, ry] with rx, ry > 0")
        if rx <= 0 or ry <= 0:
            _fail(f"{field}.ellipse", "[cx, cy, rx, ry] with rx, ry > 0", r["ellipse"])
        default_feather = 0.25 * min(rx, ry)
        shape = {"ellipse": [cx, cy, rx, ry]}
    else:
        x, y, w, h = _numbers(r["rect"], f"{field}.rect", 4, "[x, y, w, h] with w, h > 0")
        if w <= 0 or h <= 0:
            _fail(f"{field}.rect", "[x, y, w, h] with w, h > 0", r["rect"])
        default_feather = 0.125 * min(w, h)
        shape = {"rect": [x, y, w, h]}
    shape["feather"] = _num(r["feather"], f"{field}.feather", 0, 4096) if "feather" in r else round(default_feather, 2)
    return shape


def _region_box(region: dict, images: dict[str, np.ndarray], field: str) -> tuple[float, float, float, float]:
    """(cx, cy, half_w, half_h) of a region's core shape; for a mask, of its pixels >= 50%."""
    if "ellipse" in region:
        cx, cy, rx, ry = region["ellipse"]
        return cx, cy, rx, ry
    if "rect" in region:
        x, y, w, h = region["rect"]
        return x + w / 2, y + h / 2, w / 2, h / 2
    ys, xs = np.nonzero(mask_from_rgba(images[region["mask"]]) >= 128)
    if len(xs) == 0:
        raise PackError(f"{region['mask']} ({field}.mask): the mask is empty (no pixel >= 50%)")
    return ((xs.min() + xs.max()) / 2, (ys.min() + ys.max()) / 2,
            (xs.max() - xs.min() + 1) / 2, (ys.max() - ys.min() + 1) / 2)


def _scaled_region(region: dict, sx: float, sy: float, drop: float, feather: float) -> dict:
    """The face default: the head shape scaled about its centre, moved down by `drop` x its half height."""
    if "mask" in region:
        return dict(region)
    if "ellipse" in region:
        cx, cy, rx, ry = region["ellipse"]
        shape = {"ellipse": [round(cx, 2), round(cy + drop * ry, 2), round(rx * sx, 2), round(ry * sy, 2)]}
    else:
        x, y, w, h = region["rect"]
        cx, cy = x + w / 2, y + h / 2 + drop * h / 2
        shape = {"rect": [round(cx - w * sx / 2, 2), round(cy - h * sy / 2, 2), round(w * sx, 2), round(h * sy, 2)]}
    shape["feather"] = round(region["feather"] * feather, 2)
    return shape


def _parse_deformers(v: Any) -> dict:
    if not isinstance(v, dict):
        _fail("rig.deformers", "an object {name: [{at, radius, move}, ...]}", v)
    out = {}
    for name, pts in v.items():
        if _is_extension_key(name):
            continue
        f = f"rig.deformers.{name}"
        _str(name, "rig.deformers key", NAME_RE, "a name")
        pts = pts if isinstance(pts, list) else [pts]
        if not pts:
            _fail(f, "a non-empty list of {at, radius, move}", pts)
        out[name] = []
        for i, p in enumerate(pts):
            d = _obj(p, f"{f}[{i}]", required=("at", "radius", "move"))
            out[name].append({"at": _numbers(d["at"], f"{f}[{i}].at", 2, "[x, y] canvas coordinates"),
                              "radius": _num(d["radius"], f"{f}[{i}].radius", 0.5, 4096, "a radius in pixels"),
                              "move": _numbers(d["move"], f"{f}[{i}].move", 2, "[dx, dy] pixels at weight 1")})
    return out


def _resolve_rig(v: Any, size: tuple[int, int]) -> dict:
    """Validates the rig and fills the size-scaled defaults. Defaults derived from the head region (face, body,
    neck) are filled by _fill_rig_defaults once images are loaded, because a head mask is an image."""
    r = _obj(v, "rig", required=("regions",),
             optional=("neck", "pin_margin", "pin_edges", "motion_scale", "head", "breath", "deformers"))
    regions_v = _obj(r["regions"], "rig.regions", required=("head",), optional=REGION_NAMES[1:])
    regions = {name: _parse_region(regions_v[name], f"rig.regions.{name}") for name in REGION_NAMES
               if name in regions_v}
    w, h = size
    s = min(w, h) / 512.0
    rig: dict = {"regions": regions}
    if "neck" in r:
        nx, ny = _numbers(r["neck"], "rig.neck", 2, "[x, y] canvas coordinates")
        if not (0 <= nx <= w - 1 and 0 <= ny <= h - 1):
            _fail("rig.neck", f"a point inside the {w}x{h} canvas", r["neck"])
        rig["neck"] = [nx, ny]
    rig["pin_margin"] = _num(r.get("pin_margin", max(1, round(DEFAULT_PIN_MARGIN * s))), "rig.pin_margin",
                             1, min(w, h) / 2, "pixels")
    # Which canvas edges stay put ([left, top, right, bottom]). A pack normally omits it (all pinned); a working copy
    # cropped out of a larger canvas (rig2d.scale) pins only the edges that are edges of the original canvas.
    pins = r.get("pin_edges", [True, True, True, True])
    if not isinstance(pins, list) or len(pins) != 4 or not all(isinstance(b, bool) for b in pins):
        _fail("rig.pin_edges", "[left, top, right, bottom] booleans", pins)
    rig["pin_edges"] = list(pins)
    # Pixels of motion per pixel of the 512 reference: the animator multiplies its built-in pixel amounts (nods, bobs,
    # drift, limits) by this. Default min(W, H) / 512; a scaled working copy writes the original value x its scale.
    rig["motion_scale"] = _num(r.get("motion_scale", round(s, 6)), "rig.motion_scale", 0.01, 64)
    hd = _obj(r.get("head", {}), "rig.head", optional=("turn_px", "face_turn_px"))
    rig["head"] = {"turn_px": _num(hd.get("turn_px", round(DEFAULT_TURN_PX * s, 3)), "rig.head.turn_px", -256, 256),
                   "face_turn_px": _num(hd.get("face_turn_px", round(DEFAULT_FACE_TURN_PX * s, 3)),
                                        "rig.head.face_turn_px", -256, 256)}
    br = _obj(r.get("breath", {}), "rig.breath", optional=("amp_px", "ground"))
    rig["breath"] = {"amp_px": _num(br.get("amp_px", round(DEFAULT_BREATH_AMP_PX * s, 3)), "rig.breath.amp_px",
                                    -256, 256)}
    if "ground" in br:  # checked against the neck (which may be a default) in _fill_rig_defaults
        rig["breath"]["ground"] = _num(br["ground"], "rig.breath.ground", -16 * MAX_SIDE, 16 * MAX_SIDE)
    rig["deformers"] = _parse_deformers(r.get("deformers", {}))
    return rig


def _fill_rig_defaults(rig: dict, size: tuple[int, int], images: dict[str, np.ndarray]) -> None:
    """Face, body and neck defaults derived from the head region (documented in PACK_FORMAT.md)."""
    w, h = size
    regions = rig["regions"]
    head = regions["head"]
    cx, cy, _, hh = _region_box(head, images, "rig.regions.head")
    bottom = cy + hh
    if "face" not in regions:
        regions["face"] = _scaled_region(head, FACE_SCALE_X, FACE_SCALE_Y, FACE_DROP, FACE_FEATHER)
    if "body" not in regions:
        top = min(h - 1.0, round(bottom - BODY_OVERLAP * 2 * hh, 2))
        feather = head.get("feather", 0.25 * hh)
        regions["body"] = {"rect": [0.0, top, float(w), float(h) - top], "feather": round(feather * BODY_FEATHER, 2)}
    if "neck" not in rig:
        rig["neck"] = [round(min(max(cx, 0.0), w - 1.0), 2), round(min(max(bottom, 0.0), h - 1.0), 2)]
    # Breathing lifts everything above the neck by amp_px and fades to nothing at the ground line (default: the
    # canvas bottom), so shoulders and chest rise less the lower they are.
    ground = rig["breath"].setdefault("ground", float(h))
    if ground < rig["neck"][1] + 1.0:
        _fail("rig.breath.ground", f"a y below the neck ({rig['neck'][1]:g}) by at least 1 px", ground)
    rig["regions"] = {name: regions[name] for name in REGION_NAMES if name in regions}


def _parse_poster(v: Any, size: tuple[int, int]) -> dict:
    """poster.crop [x, y, w, h]: the framing of the poster and of the video (rig2d.frame); default the whole canvas."""
    p = _obj(v, "poster", optional=("crop",))
    if "crop" not in p:
        return {"crop": [0, 0, size[0], size[1]]}
    crop = _rect(p["crop"], "poster.crop", size)
    if crop[2] < 16 or crop[3] < 16:
        _fail("poster.crop", "[x, y, w, h] with w, h >= 16", p["crop"])
    return {"crop": crop}


def _parse_look(v: Any, field: str, parts: dict, deformers: dict) -> dict:
    look = _obj(v, field, optional=LOOK_KEYS)
    brow_states = parts["brows"]["states"] if parts["brows"] else {}
    for key, names, what in (("eyes", parts["eyes"][0]["states"], "an eye state"),
                             ("mouth_rest", parts["mouth"]["shapes"], "a mouth shape"),
                             ("brows", brow_states, "a brow state")):
        # The str check comes first: a list or object is unhashable and would break the membership test.
        if key in look and (not isinstance(look[key], str) or look[key] not in names):
            _fail(f"{field}.{key}", f"{what} ({', '.join(sorted(names)) or 'the pack has none'})", look[key])
    for key, known, lo, hi in (("overlays", parts["overlays"], 0.0, 1.0), ("deform", deformers, -2.0, 2.0)):
        if key in look:
            if not isinstance(look[key], dict):
                _fail(f"{field}.{key}", "an object {name: weight}", look[key])
            for name, weight in look[key].items():
                if name not in known:
                    _fail(f"{field}.{key}.{name}", f"a name defined in the pack ({', '.join(sorted(known)) or 'none'})",
                          name)
                _num(weight, f"{field}.{key}.{name}", lo, hi)
    if "gaze" in look:
        gx, gy = _numbers(look["gaze"], f"{field}.gaze", 2, "[x, y] in -1..1")
        if not (-1 <= gx <= 1 and -1 <= gy <= 1):
            _fail(f"{field}.gaze", "[x, y] in -1..1", look["gaze"])
    return look


def _parse_idle(v: Any) -> dict:
    if not isinstance(v, dict):
        _fail("idle", "an object", v)
    idle = {k: val for k, val in v.items() if not _is_extension_key(k)}
    if "blink_every_s" in idle:
        lo, hi = _numbers(idle["blink_every_s"], "idle.blink_every_s", 2, "[min, max] seconds, 0 < min <= max <= 60")
        if not 0 < lo <= hi <= 60:
            _fail("idle.blink_every_s", "[min, max] seconds, 0 < min <= max <= 60", idle["blink_every_s"])
    return idle


def _image_refs(spec: dict) -> list[tuple[str, str, tuple[int, int], bool, str]]:
    """Every image reference: (path, field, (w, h), exact, what the size must match). exact=False means "at most
    w x h": an iris may be any size up to its eye rect (it is drawn clipped to the rect, so anything larger can never
    show, and the renderer's pre-shifted iris copies would grow with it; a full-canvas iris is a layer that the
    importer crops, see PACK_FORMAT.md 10.3)."""
    refs = []
    w, h = spec["size"]
    parts = spec["parts"]

    def add_parts(p: dict, prefix: str, only: dict | None) -> None:
        """Adds the references of `p` (top-level parts) or, with `only`, of a variant's overrides."""
        for i, eye in enumerate(p["eyes"]):
            ex, ey, ew, eh = eye["rect"]
            src = eye if only is None else only.get("eyes", {}).get(i, {})
            for state, path in src.get("states", {}).items():
                refs.append((path, f"{prefix}.eyes[{i}].states.{state}", (ew, eh), True, "the rect's w x h"))
            iris = src.get("iris") if only is not None else eye["iris"]
            if iris:
                if "image" in iris:
                    refs.append((iris["image"], f"{prefix}.eyes[{i}].iris.image", (ew, eh), False,
                                 "the eye rect's w x h; crop the iris to its own size"))
                for state, path in iris.get("clip", {}).items():
                    refs.append((path, f"{prefix}.eyes[{i}].iris.clip.{state}", (ew, eh), True,
                                 "the eye rect's w x h"))
                for state, path in iris.get("over", {}).items():
                    refs.append((path, f"{prefix}.eyes[{i}].iris.over.{state}", (ew, eh), True,
                                 "the eye rect's w x h"))
        mouth = p["mouth"] if only is None else only.get("mouth", {})
        for shape, path in mouth.get("shapes", {}).items():
            refs.append((path, f"{prefix}.mouth.shapes.{shape}", tuple(parts["mouth"]["rect"][2:]), True,
                         "the rect's w x h"))
        brows = p["brows"] if only is None else only.get("brows", {})
        for state, path in (brows or {}).get("states", {}).items():
            refs.append((path, f"{prefix}.brows.states.{state}", tuple(parts["brows"]["rect"][2:]), True,
                         "the rect's w x h"))
        overlays = p["overlays"] if only is None else only.get("overlays", {})
        for name, o in overlays.items():
            refs.append((o["image"], f"{prefix}.overlays.{name}.image", tuple(parts["overlays"][name]["rect"][2:]),
                         True, "the rect's w x h"))

    add_parts(parts, "parts", None)
    for i, v in enumerate(spec["variants"]):
        refs.append((v["base"], f"variants[{i}].base", (w, h), True, "the canvas size"))
        add_parts(parts, f"variants[{i}].parts", v["parts"])
    for name, region in spec["rig"]["regions"].items():
        if "mask" in region:
            refs.append((region["mask"], f"rig.regions.{name}.mask", (w, h), True, "the canvas size"))
    return refs


def _check_sums(directory: str, hashes: dict[str, str]) -> None:
    """Verifies SHA256SUMS (written by the importer) when present: catches partial copies and hand edits."""
    path = os.path.join(directory, SUMS_FILE)
    if not os.path.exists(path):
        return
    listed: dict[str, str] = {}
    with open(path, encoding="utf-8") as fh:
        for n, line in enumerate(fh, 1):
            line = line.rstrip("\n")
            m = re.match(r"^([0-9a-f]{64}) [ *](.+)$", line)
            if not m:
                raise PackError(f"{SUMS_FILE}: line {n}: expected '<sha256 hex>  <path>', got {_show(line)}")
            listed[m.group(2)] = m.group(1)
    for rel, digest in sorted(hashes.items()):
        if rel not in listed:
            raise PackError(f"{SUMS_FILE}: {rel} is not listed (re-run the importer, or delete {SUMS_FILE})")
        if listed[rel] != digest:
            raise PackError(f"{SUMS_FILE}: {rel} changed since import: expected sha256 {listed[rel][:12]}..., got "
                            f"{digest[:12]}... (re-run the importer, or delete {SUMS_FILE})")
    extra = sorted(set(listed) - set(hashes))
    if extra:
        raise PackError(f"{SUMS_FILE}: lists {extra[0]}, which pack.json does not reference")


def load_pack(path: str | os.PathLike) -> Pack:
    """Loads and validates the pack in directory `path`. Raises PackError (one line: file, field, expected/got)."""
    directory = os.path.realpath(os.fspath(path))
    pj = os.path.join(directory, "pack.json")
    if not os.path.isdir(directory):
        raise PackError(f"{os.fspath(path)}: not a directory")
    if not os.path.isfile(pj):
        raise PackError(f"{os.fspath(path)}: no pack.json (not a pack directory)")
    try:
        with open(pj, "rb") as fh:
            raw = fh.read()
    except OSError as e:
        raise PackError(f"pack.json: cannot read ({e.strerror}) in {directory}") from None
    try:
        doc = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as e:
        raise PackError(f"pack.json: invalid JSON: {e}") from None
    if not isinstance(doc, dict) or doc.get("format") != FORMAT:
        raise PackError(f'pack.json: format: expected "{FORMAT}", got '
                        f"{_show(doc.get('format') if isinstance(doc, dict) else doc)}")
    if doc.get("version") != VERSION or isinstance(doc.get("version"), bool):  # true == 1 in Python
        raise PackError(f"pack.json: version: expected {VERSION} (this loader reads format v{VERSION}), got "
                        f"{_show(doc.get('version'))}")
    d = _obj(doc, "(top level)", required=("format", "version", "id", "size", "variants", "parts", "rig"),
             optional=("label", "background", "expressions", "idle", "poster"))
    if not isinstance(d["size"], list) or len(d["size"]) != 2:
        _fail("size", "[W, H]", d["size"])
    # Any W and H (portrait, square or landscape, odd sizes too): the video is always a crop of the canvas scaled to
    # the size a call asks for (rig2d.frame), never the canvas itself.
    size = (_int(d["size"][0], "size[0] (W)", 64, MAX_SIDE), _int(d["size"][1], "size[1] (H)", 64, MAX_SIDE))
    background = _color(d["background"], "background") if "background" in d else [0, 0, 0]
    parts = _parse_parts(d["parts"], size)
    rig = _resolve_rig(d["rig"], size)
    spec = {
        "format": FORMAT, "version": VERSION,
        "id": _str(d["id"], "id", ID_RE, "an id"),
        "label": _str(d.get("label", d["id"]), "label"),
        "size": list(size), "background": background,
        "variants": _parse_variants(d["variants"], parts, background),
        "parts": parts, "rig": rig, "poster": _parse_poster(d.get("poster", {}), size),
    }
    exprs = d.get("expressions", {})
    if not isinstance(exprs, dict):
        _fail("expressions", "an object {name: look}", exprs)
    spec["expressions"] = {_str(name, "expressions key", NAME_RE, "a name"):
                           _parse_look(look, f"expressions.{name}", parts, rig["deformers"])
                           for name, look in exprs.items() if not _is_extension_key(name)}
    spec["idle"] = _parse_idle(d.get("idle", {}))

    images: dict[str, np.ndarray] = {}
    hashes = {"pack.json": hashlib.sha256(raw).hexdigest()}
    for rel, field, expected, exact, what in _image_refs(spec):
        if rel not in images:
            full = os.path.realpath(os.path.join(directory, *rel.split("/")))
            if os.path.commonpath([full, directory]) != directory:
                raise PackError(f"{rel} ({field}): resolves outside the pack directory")
            try:
                with open(full, "rb") as fh:
                    data = fh.read()
            except OSError as e:
                raise PackError(f"{rel} ({field}): cannot read ({e.strerror})") from None
            hashes[rel] = hashlib.sha256(data).hexdigest()
            img = decode_png(data, f"{rel} ({field})")
            img.setflags(write=False)
            images[rel] = img
        got = images[rel].shape[1], images[rel].shape[0]
        bad = got != tuple(expected) if exact else (got[0] > expected[0] or got[1] > expected[1])
        if bad:
            raise PackError(f"{rel} ({field}): image is {got[0]}x{got[1]}, expected "
                            f"{'' if exact else 'at most '}{expected[0]}x{expected[1]} ({what})")
    _fill_rig_defaults(rig, size, images)
    _check_sums(directory, hashes)
    listing = sha256_listing(hashes)
    return Pack(directory, spec, images, hashlib.sha256(listing.encode()).hexdigest(), tuple(sorted(hashes)))
