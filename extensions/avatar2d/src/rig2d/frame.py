"""Framing: which part of a pack's canvas a video or a poster of a given aspect shows (docs/PACK_FORMAT.md 11).

A pack's canvas may be any shape (square, portrait such as 768x1365, landscape). What a call shows is a crop of it at
the call's aspect, scaled to the call's size:

    from rig2d.frame import frame_rect, square_size
    frame = frame_rect(pack, 448 / 768)          # [x, y, w, h] in canvas pixels
    small = view_pack(pack, frame, (448, 768), cache_dir)   # rig2d.scale: a working copy of exactly that

The pack says what it wants seen with `poster.crop` (default: the whole canvas). The frame for an aspect a = W / H is
the smallest rectangle of that aspect that contains the crop, centred on it. When that does not fit the canvas it is
shrunk (keeping the aspect) until it does, and then shows only part of the crop: on an axis where it is narrower than
the crop it is placed to keep the face (the union of the eye and mouth rects) in view, centred on it horizontally
and with the face's centre at 40% of the frame height vertically, without leaving the crop where it can. Finally the
frame is clamped into the canvas and rounded to whole pixels.

Examples (docs/PACK_FORMAT.md 11): a 768x1365 portrait canvas with crop [0, 60, 768, 1305] gives [0, 48, 768, 1317]
for 448x768 and a head-and-shoulders square [0, y, 768, 768] for a square call; the 512x512 reference layout gives
[x, 0, 299, 512] for 448x768 (its face column) and the whole canvas for a square call.
"""
from __future__ import annotations

import math

FACE_HEIGHT = 0.4   # where the face's centre sits in a frame shorter than the crop (fraction of the frame height)


def face_box(pack) -> tuple[float, float, float, float]:
    """(x0, y0, x1, y1): the union of every eye part's rect and the mouth rect, in canvas pixels."""
    parts = pack.spec["parts"]
    rects = [e["rect"] for e in parts["eyes"]] + [parts["mouth"]["rect"]]
    return (min(r[0] for r in rects), min(r[1] for r in rects),
            max(r[0] + r[2] for r in rects), max(r[1] + r[3] for r in rects))


def frame_rect(pack, aspect: float) -> list[int]:
    """[x, y, w, h] integer canvas pixels: the part of `pack`'s canvas a picture of aspect W / H = `aspect` shows."""
    if not (isinstance(aspect, (int, float)) and math.isfinite(aspect) and aspect > 0):
        raise ValueError(f"aspect must be a positive number, got {aspect!r}")
    cw_canvas, ch_canvas = pack.size
    cx, cy, cw, ch = pack.poster_crop
    fw = max(cw, ch * aspect)
    fh = fw / aspect
    s = min(1.0, cw_canvas / fw, ch_canvas / fh)
    fw, fh = fw * s, fh * s
    # whole pixels, the aspect kept as closely as the canvas allows
    iw = min(cw_canvas, max(1, round(fw)))
    ih = min(ch_canvas, max(1, round(iw / aspect)))
    if abs(ih * aspect - iw) > 1.0:          # the height hit the canvas: derive the width from it instead
        iw = min(cw_canvas, max(1, round(ih * aspect)))
    fx0, fy0, fx1, fy1 = face_box(pack)
    x = cx + cw / 2.0 - iw / 2.0
    y = cy + ch / 2.0 - ih / 2.0
    if iw < cw:   # narrower than the crop: centred on the face, inside the crop
        x = min(max((fx0 + fx1) / 2.0 - iw / 2.0, cx), cx + cw - iw)
    if ih < ch:   # shorter than the crop: the face's centre at FACE_HEIGHT, inside the crop
        y = min(max((fy0 + fy1) / 2.0 - FACE_HEIGHT * ih, cy), cy + ch - ih)
    x = int(round(min(max(x, 0.0), cw_canvas - iw)))
    y = int(round(min(max(y, 0.0), ch_canvas - ih)))
    return [x, y, int(iw), int(ih)]


def square_size(frame: list[int], side: int) -> int:
    """The output side of a square call asking for at most `side` px: the frame's own size when smaller (a square
    call never enlarges), always even (video encoders need even sizes)."""
    out = min(int(side), int(min(frame[2], frame[3])))
    return max(64, out - out % 2)
