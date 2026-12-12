"""`python -m rig2d.placeholder --out DIR [--layout square|portrait]`: writes the abstract geometric test character
in importer input form.

The placeholder exists so every part of rig2d can be built and tested without any real character art. It is made of
flat-coloured simple shapes only (a soft rounded-rectangle head in a muted tone, a plain band on top that the rig
treats as the "hair" region, ellipse eyes, geometric mouths, bar brows) and deliberately resembles no existing
character or mascot. Two layouts:
  square    exactly the reference layout: a 512x512 canvas, the eyes rect 320x92 at (88, 156) and the mouth rect 64x48
            at (221, 286), so it exercises the same geometry a real pack built for that layout would;
  portrait  the same drawing 1.5x larger on a 768x1365 canvas (odd height on purpose) with shoulders and a chest panel
            below, and poster.crop [0, 60, 768, 1305]: the shape of a 448x768 call (docs/PACK_FORMAT.md 11).

Output (the input of `python -m rig2d.importer`, see docs/PACK_FORMAT.md):
  DIR/base.png, DIR/night_base.png       day and night variant bases (transparent background: the pack colour shows)
  DIR/sprites/eyes_<state>.png           open half closed wide smile (+ iris, clip_<state>, over_<state>)
  DIR/sprites/mouth_<shape>.png          X A I U E O smile, clearly distinct in area and aspect
  DIR/sprites/brows_<state>.png          neutral up knit
  DIR/sprites/overlay_blush.png
  DIR/sprites/variants/night/...         night-palette overrides (brows, blush), picked up by the importer by name
  DIR/rects.json                         layout, iris, variants, hair region, smile_corners deformer, looks

Drawing: every shape is rasterised with cv2 LINE_AA at 4x and averaged down in premultiplied space (INTER_AREA), which
gives clean anti-aliased edges without dark fringes; PNGs are written at maximum compression and stay a few KB.
"""
from __future__ import annotations

import argparse
import os
import sys

import cv2
import numpy as np

from rig2d.pack import dump_json

W = H = 512                       # the design space: every coordinate below is in the 512 reference layout
EYES_RECT = [88, 156, 320, 92]
MOUTH_RECT = [221, 286, 64, 48]
BROWS_RECT = [100, 120, 300, 40]
BLUSH_RECT = [120, 250, 272, 40]
AXIS_X = 250.0                    # the face's vertical axis (eyes and mouth are drawn symmetric about it)
EYE_CENTERS = [(170.0, 202.0), (330.0, 202.0)]
OPEN_R, WIDE_R = (34.0, 21.0), (36.0, 26.0)  # eye-white radii of the open and wide states
MOUTH_CENTER = (250.0, 310.0)
SS = 4                            # supersampling factor
LAYOUTS = {  # output canvas (W, H) and the design -> canvas transform x' = k x + dx, y' = k y + dy
    "square": {"size": (512, 512), "k": 1.0, "dx": 0.0, "dy": 0.0, "id": "placeholder-geo",
               "label": "Geometric placeholder", "crop": None},
    "portrait": {"size": (768, 1365), "k": 1.5, "dx": 0.0, "dy": 120.0, "id": "placeholder-portrait",
                 "label": "Geometric placeholder (portrait)", "crop": [0, 60, 768, 1305]},
}
_L = dict(LAYOUTS["square"])      # the layout being drawn (write() sets it)
SHIFT = 4                         # cv2 fractional bits for sub-pixel shape coordinates

DAY = {"background": [236, 240, 245], "body": (112, 126, 152), "neck": (196, 182, 168), "head": (214, 200, 186),
       "cap": (96, 102, 126), "brow": (84, 78, 88), "blush": (232, 146, 146), "panel": (150, 162, 186)}
NIGHT = {"background": [30, 34, 48], "body": (62, 70, 98), "neck": (134, 134, 154), "head": (152, 152, 172),
         "cap": (50, 54, 80), "brow": (52, 50, 66), "blush": (196, 128, 176), "panel": (88, 98, 132)}
LINE = (58, 60, 72)
WHITE = (250, 250, 247)
IRIS = (86, 116, 146)
PUPIL = (38, 42, 54)
LIP = (120, 70, 78)
MOUTH_IN = (104, 50, 60)
TONGUE = (198, 122, 126)
TEETH = (246, 244, 238)


def _rect(r: list[int]) -> list[int]:
    """A design-space rect on the output canvas (whole pixels)."""
    k, dx, dy = _L["k"], _L["dx"], _L["dy"]
    return [int(round(r[0] * k + dx)), int(round(r[1] * k + dy)), int(round(r[2] * k)), int(round(r[3] * k))]


def _pt(x: float, y: float) -> list[float]:
    return [round(x * _L["k"] + _L["dx"], 2), round(y * _L["k"] + _L["dy"], 2)]


class Layer:
    """A premultiplied RGBA drawing surface at SS x resolution. Shapes are given in the design space (the 512
    reference layout) and land on the output canvas through the layout's transform; `w, h, ox, oy` are output pixels.
    A `local` layer (the iris) has no offset, only the scale."""

    def __init__(self, w: int, h: int, ox: float = 0.0, oy: float = 0.0, local: bool = False):
        """`ox, oy`: canvas position of the layer's top-left, so shapes can be given in canvas coordinates."""
        self.w, self.h, self.ox, self.oy = w, h, ox, oy
        self.k = _L["k"]
        self.dx, self.dy = (0.0, 0.0) if local else (_L["dx"], _L["dy"])
        self.pm = np.zeros((h * SS, w * SS, 4), np.float32)

    def mask(self) -> np.ndarray:
        return np.zeros((self.h * SS, self.w * SS), np.uint8)

    def pt(self, x: float, y: float) -> tuple[int, int]:
        x, y = x * self.k + self.dx, y * self.k + self.dy
        return (int(round((x - self.ox) * SS * (1 << SHIFT))), int(round((y - self.oy) * SS * (1 << SHIFT))))

    def ax(self, rx: float, ry: float) -> tuple[int, int]:
        return int(round(rx * self.k * SS * (1 << SHIFT))), int(round(ry * self.k * SS * (1 << SHIFT)))

    def ellipse(self, m: np.ndarray, c: tuple[float, float], r: tuple[float, float], width: float = -1,
                arc: tuple[float, float] = (0, 360)) -> np.ndarray:
        """Filled ellipse (width < 0) or an arc stroke; angles in degrees, clockwise from +x (y points down)."""
        t = -1 if width < 0 else max(1, round(width * self.k * SS))
        cv2.ellipse(m, self.pt(*c), self.ax(*r), 0, arc[0], arc[1], 255, t, cv2.LINE_AA, SHIFT)
        return m

    def line(self, m: np.ndarray, points: list[tuple[float, float]], width: float) -> np.ndarray:
        """A round-capped polyline stroke."""
        pts = np.array([self.pt(*p) for p in points], np.int32)
        cv2.polylines(m, [pts], False, 255, max(1, round(width * self.k * SS)), cv2.LINE_AA, SHIFT)
        return m

    def rounded_rect(self, m: np.ndarray, x0: float, y0: float, x1: float, y1: float, r: float) -> np.ndarray:
        pts = []
        for cx, cy, a0 in ((x1 - r, y0 + r, -90), (x1 - r, y1 - r, 0), (x0 + r, y1 - r, 90), (x0 + r, y0 + r, 180)):
            for a in np.linspace(a0, a0 + 90, 24):
                pts.append(self.pt(cx + r * np.cos(np.radians(a)), cy + r * np.sin(np.radians(a))))
        cv2.fillPoly(m, [np.array(pts, np.int32)], 255, cv2.LINE_AA, SHIFT)
        return m

    def paint(self, m: np.ndarray, rgb: tuple[int, int, int], alpha: float = 1.0) -> None:
        """Composites flat colour `rgb` through coverage mask `m` (premultiplied 'over')."""
        cov = m.astype(np.float32)[..., None] * (alpha / 255.0)
        self.pm *= 1.0 - cov
        self.pm += cov * np.float32([*rgb, 255])

    def rgba(self) -> np.ndarray:
        """Box-filters down to 1x in premultiplied space and un-premultiplies to straight RGBA uint8."""
        small = cv2.resize(self.pm, (self.w, self.h), interpolation=cv2.INTER_AREA)
        a = small[..., 3:4]
        rgb = np.where(a > 0, small[..., :3] * 255.0 / np.maximum(a, 1e-6), 0.0)
        return np.clip(np.dstack([rgb, a]) + 0.5, 0, 255).astype(np.uint8)


def _and(a: np.ndarray, b: np.ndarray) -> np.ndarray:
    return np.minimum(a, b)


def _blur(m: np.ndarray, sigma: float) -> np.ndarray:
    return cv2.GaussianBlur(m, (0, 0), sigma * _L["k"] * SS)


# ------------------------------------------------------------------------------------------------------------ art

def draw_base(pal: dict) -> np.ndarray:
    """Body, neck, head and the top band; no eyes, mouth or brows (those are sprites). The portrait layout's body
    runs past the canvas bottom, with a plain chest panel and a V collar, so breathing has shoulders and a chest to
    move."""
    cw, ch = _L["size"]
    k, dx, dy = _L["k"], _L["dx"], _L["dy"]
    L = Layer(cw, ch)
    portrait = ch > cw
    if portrait:
        L.paint(L.rounded_rect(L.mask(), 34, 420, 478, 1000, 110), pal["body"])
        L.paint(L.rounded_rect(L.mask(), 178, 560, 322, 700, 22), pal["panel"])
        L.paint(L.line(L.mask(), [(212, 432), (250, 500), (288, 432)], 6.0), pal["panel"])
    else:
        L.paint(L.rounded_rect(L.mask(), 64, 420, 448, 620, 96), pal["body"])
    L.paint(L.rounded_rect(L.mask(), 222, 352, 278, 440, 14), pal["neck"])
    head = L.rounded_rect(L.mask(), 106, 64, 394, 392, 112)
    L.paint(head, pal["head"])
    # The top band: the head silhouette grown by 6 px, above a gentle curve (flat colour, no strands).
    g = int(round(12 * k * SS))
    grown = cv2.dilate(head, cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (g + 1, g + 1)))
    ys, xs = np.mgrid[0:ch * SS, 0:cw * SS].astype(np.float32) / SS
    xs, ys = (xs - dx) / k, (ys - dy) / k        # back to the design space
    edge = 108.0 + 22.0 * ((xs - AXIS_X) / 150.0) ** 2
    above = np.clip((edge - ys) * k * SS + 0.5, 0, 1) * 255  # anti-aliased curve
    L.paint(_and(grown, above.astype(np.uint8)), pal["cap"])
    return L.rgba()


def _eye_layer() -> Layer:
    x, y, w, h = _rect(EYES_RECT)
    return Layer(w, h, x, y)


def eye_open(r: tuple[float, float], outline_only: bool = False, clip: bool = False) -> np.ndarray:
    """An open eye pair of radii r: white ellipse + outline (thicker upper lid). `outline_only` gives the iris
    "over" sprite, `clip` the iris clip mask (the white's interior)."""
    L = _eye_layer()
    for c in EYE_CENTERS:
        if clip:
            L.paint(L.ellipse(L.mask(), c, (r[0] - 1.5, r[1] - 1.5)), (255, 255, 255))
            continue
        if not outline_only:
            L.paint(L.ellipse(L.mask(), c, r), WHITE)
        L.paint(L.ellipse(L.mask(), c, r, 3.0, (0, 180)), LINE)
        L.paint(L.ellipse(L.mask(), c, r, 5.0, (180, 360)), LINE)
    return L.rgba()


def eye_half() -> np.ndarray:
    """The lower part of the open eye under a straight lid line, with the iris baked in at rest."""
    L = _eye_layer()
    r = OPEN_R
    for cx, cy in EYE_CENTERS:
        lid = cy - 3.0
        below = L.mask()
        cv2.rectangle(below, L.pt(cx - 60, lid), L.pt(cx + 60, cy + 40), 255, -1, cv2.LINE_AA, SHIFT)
        white = _and(L.ellipse(L.mask(), (cx, cy), r), below)
        L.paint(white, WHITE)
        L.paint(_and(L.ellipse(L.mask(), (cx, cy + 1), (13, 13)), white), IRIS)
        L.paint(_and(L.ellipse(L.mask(), (cx, cy + 1), (5.5, 5.5)), white), PUPIL)
        L.paint(_and(L.ellipse(L.mask(), (cx, cy), r, 3.0, (0, 180)), below), LINE)
        dx = r[0] * np.sqrt(1 - ((lid - cy) / r[1]) ** 2)
        L.paint(L.line(L.mask(), [(cx - dx, lid), (cx + dx, lid)], 5.0), LINE)
    return L.rgba()


def eye_arc(lower: bool) -> np.ndarray:
    """closed: a gentle lower arc (relaxed lid); smile: an upper arc."""
    L = _eye_layer()
    for cx, cy in EYE_CENTERS:
        if lower:
            L.paint(L.ellipse(L.mask(), (cx, cy + 2), (31, 7), 5.0, (0, 180)), LINE)
        else:
            L.paint(L.ellipse(L.mask(), (cx, cy + 8), (29, 13), 6.0, (180, 360)), LINE)
    return L.rgba()


def iris() -> np.ndarray:
    n = int(round(30 * _L["k"]))
    L = Layer(n, n, local=True)
    c = (n - 1) / 2.0 / _L["k"]                   # the image centre, in design units
    L.paint(L.ellipse(L.mask(), (c, c), (13, 13)), IRIS)
    L.paint(L.ellipse(L.mask(), (c, c), (5.5, 5.5)), PUPIL)
    return L.rgba()


def mouth(shape: str) -> np.ndarray:
    """Mouth shapes centred on the face axis; areas/aspects: X line, A big ~1.3, I wide flat ~4, U small round,
    E medium ~2.1, O tall ~0.73, smile an upward curve."""
    x, y, w, h = _rect(MOUTH_RECT)
    L = Layer(w, h, x, y)
    c = MOUTH_CENTER
    if shape == "X":
        L.paint(L.line(L.mask(), [(c[0] - 17, c[1]), (c[0] + 17, c[1])], 4.0), LIP)
    elif shape == "smile":
        L.paint(L.ellipse(L.mask(), (c[0], c[1] - 4), (19, 8), 4.0, (0, 180)), LIP)
    else:
        r = {"A": (17, 13), "I": (22, 5.5), "U": (7.5, 8), "E": (19, 9), "O": (11, 15)}[shape]
        inside = L.ellipse(L.mask(), c, r)
        L.paint(inside, MOUTH_IN)
        if shape in ("A", "O"):
            L.paint(_and(L.ellipse(L.mask(), (c[0], c[1] + r[1] * 0.75), (r[0] * 0.65, r[1] * 0.5)), inside),
                    TONGUE)
        if shape in ("I", "E"):
            band = L.mask()
            cv2.rectangle(band, L.pt(c[0] - 30, c[1] - 30), L.pt(c[0] + 30, c[1] - r[1] * 0.25), 255, -1,
                          cv2.LINE_AA, SHIFT)
            L.paint(_and(band, inside), TEETH)
        L.paint(L.ellipse(L.mask(), c, r, 4.0 if shape == "U" else 3.0), LIP)
    return L.rgba()


def brows(state: str, colour: tuple[int, int, int]) -> np.ndarray:
    x, y, w, h = _rect(BROWS_RECT)
    L = Layer(w, h, x, y)
    for side, (cx, _) in zip((-1, 1), EYE_CENTERS):
        inner, outer = cx - side * 26, cx + side * 26      # inner end faces the face axis
        if state == "neutral":
            pts = [(outer, 142), (inner, 142)]
        elif state == "up":
            pts = [(outer, 137), (cx, 130), (inner, 135)]
        else:  # knit: inner ends pulled down toward the axis
            pts = [(outer, 138), (inner + side * 4, 149)]
        L.paint(L.line(L.mask(), pts, 7.0), colour)
    return L.rgba()


def blush(colour: tuple[int, int, int]) -> np.ndarray:
    x, y, w, h = _rect(BLUSH_RECT)
    L = Layer(w, h, x, y)
    m = L.mask()
    for cx in (160.0, 340.0):
        L.ellipse(m, (cx, 270.0), (24, 8))
    L.paint(_blur(m, 3.0), colour, 0.55)
    return L.rgba()


# ----------------------------------------------------------------------------------------------------------- write

def rects_json() -> dict:
    """The importer input: the reference layout plus everything the importer cannot discover from file names."""
    k = _L["k"]
    n = lambda v: round(v * k, 2) if k != 1 else v  # noqa: E731 - lengths (keeps the square layout's integers)
    doc = {
        "size": list(_L["size"]),
        "id": _L["id"],
        "label": _L["label"],
        "background": DAY["background"],
        "eyes": {"rect": _rect(EYES_RECT), "iris": {"centers": [_pt(*c) for c in EYE_CENTERS] if k != 1 else
                                                     [list(c) for c in EYE_CENTERS], "range": [n(10), n(5)]}},
        "mouth": {"rect": _rect(MOUTH_RECT)},
        "brows": {"rect": _rect(BROWS_RECT)},
        "overlays": {"blush": {"rect": _rect(BLUSH_RECT)}},
        "variants": [{"id": "base", "label": "Day"},
                     {"id": "night", "label": "Night", "base": "night_base.png", "background": NIGHT["background"]}],
        "rig": {
            "regions": {"hair": {"ellipse": [*(_pt(AXIS_X, 72) if k != 1 else [AXIS_X, 72]), n(185), n(40)],
                                 "feather": n(20)}},
            "deformers": {"smile_corners": [{"at": _pt(233, 310) if k != 1 else [233, 310], "radius": n(12),
                                             "move": [n(-1), n(-3)]},
                                            {"at": _pt(267, 310) if k != 1 else [267, 310], "radius": n(12),
                                             "move": [n(1), n(-3)]}]},
        },
        "expressions": {
            "smile": {"eyes": "smile", "mouth_rest": "smile", "overlays": {"blush": 0.8},
                      "deform": {"smile_corners": 1}},
            "surprised": {"eyes": "wide", "brows": "up"},
            "thinking": {"brows": "knit", "gaze": [0.7, -0.8]},
            "eyes_wide": {"eyes": "wide", "brows": "up"},
        },
        "idle": {"blink_every_s": [3.0, 6.0]},
    }
    if _L["crop"]:
        doc["poster"] = {"crop": list(_L["crop"])}
    return doc


def _save(path: str, img: np.ndarray) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    if img.ndim == 3:
        img = cv2.cvtColor(img, cv2.COLOR_RGBA2BGRA)
    ok, data = cv2.imencode(".png", img, [cv2.IMWRITE_PNG_COMPRESSION, 9])
    if not ok:
        raise OSError(f"cannot encode {path}")
    with open(path, "wb") as fh:
        fh.write(data.tobytes())


def write(out: str, layout: str = "square") -> list[str]:
    """Writes the placeholder source tree into `out` (created; existing files of the same name are replaced) in the
    given layout ("square": the 512x512 reference layout; "portrait": 768x1365). Returns the written paths relative to
    `out`."""
    if layout not in LAYOUTS:
        raise ValueError(f"layout must be one of {sorted(LAYOUTS)}, got {layout!r}")
    _L.clear()
    _L.update(LAYOUTS[layout])
    sprites: dict[str, np.ndarray] = {
        "eyes_half": eye_half(), "eyes_closed": eye_arc(True), "eyes_smile": eye_arc(False), "eyes_iris": iris(),
        "overlay_blush": blush(DAY["blush"]),
    }
    for state, radii in (("open", OPEN_R), ("wide", WIDE_R)):
        sprites[f"eyes_{state}"] = eye_open(radii)
        sprites[f"eyes_clip_{state}"] = eye_open(radii, clip=True)[..., 3]   # grayscale mask
        sprites[f"eyes_over_{state}"] = eye_open(radii, outline_only=True)
    for shape in ("X", "A", "I", "U", "E", "O", "smile"):
        sprites[f"mouth_{shape}"] = mouth(shape)
    for state in ("neutral", "up", "knit"):
        sprites[f"brows_{state}"] = brows(state, DAY["brow"])
        sprites[f"variants/night/brows_{state}"] = brows(state, NIGHT["brow"])
    sprites["variants/night/overlay_blush"] = blush(NIGHT["blush"])
    files = {"base.png": draw_base(DAY), "night_base.png": draw_base(NIGHT)}
    files.update({f"sprites/{name}.png": img for name, img in sprites.items()})
    for rel, img in files.items():
        _save(os.path.join(out, *rel.split("/")), img)
    with open(os.path.join(out, "rects.json"), "w", encoding="utf-8") as fh:
        fh.write(dump_json(rects_json()))
    return sorted(files) + ["rects.json"]


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(prog="python -m rig2d.placeholder",
                                 description="Write the abstract geometric placeholder character (importer input).")
    ap.add_argument("--out", required=True, help="output directory (e.g. examples/placeholder/src)")
    ap.add_argument("--layout", choices=sorted(LAYOUTS), default="square",
                    help="square: the 512x512 reference layout (default); portrait: 768x1365 with shoulders and chest")
    args = ap.parse_args(argv)
    try:
        written = write(args.out, args.layout)
    except OSError as e:
        print(f"error: {e}", file=sys.stderr)
        return 1
    print(f"wrote {len(written)} files to {args.out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
