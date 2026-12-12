"""Measurement marker (off unless the service runs with --marker): a 32-cell black/white strip over the bottom 16 rows
of every frame, so a receiver can tell which reply frame (and so which 40 ms of that reply's audio) a decoded video frame
was drawn for. A measurement aid only.

Bits, MSB first within each field, one cell each (cell width = frame width // 32, cell height 16 rows):

    0-1   sync 1, 0
    2     speech (1 = a reply frame, 0 = idle)
    3-10  turn (reply number mod 256; idle frames carry the last reply's number)
    11-22 idx: speech -> frame index k within the reply (its audio is the reply's samples [k*spf, (k+1)*spf));
               idle   -> the session's frame counter mod 4096
    23-25 mouth code (MOUTH_CODES; 7 = other)
    26-28 expression code (EXPR_CODES; the strongest running expression, 0 = none)
    29-31 checksum = (speech + turn + idx + mouth + expr) % 8
"""
from __future__ import annotations

import numpy as np

MOUTH_CODES = {"X": 0, "A": 1, "I": 2, "U": 3, "E": 4, "O": 5, "smile": 6}
EXPR_CODES = {"": 0, "smile": 1, "surprised": 2, "thinking": 3, "blink": 4, "nod": 5, "tilt": 6, "eyes_wide": 7}
ROWS = 16
CELLS = 32


def _bits(v: int, n: int) -> list[int]:
    return [(v >> (n - 1 - i)) & 1 for i in range(n)]


def encode(speech: bool, turn: int, idx: int, mouth: str = "X", expr: str = "") -> list[int]:
    turn, idx = turn % 256, idx % 4096
    m = MOUTH_CODES.get(mouth, 7)
    e = EXPR_CODES.get(expr, 0)
    chk = (int(speech) + turn + idx + m + e) % 8
    bits = [1, 0, int(speech)] + _bits(turn, 8) + _bits(idx, 12) + _bits(m, 3) + _bits(e, 3) + _bits(chk, 3)
    assert len(bits) == CELLS
    return bits


def draw(img: np.ndarray, speech: bool, turn: int, idx: int, mouth: str = "X", expr: str = "") -> None:
    """Draws the strip into img (H, W, C uint8) in place."""
    h, w = img.shape[:2]
    cw = w // CELLS
    for i, b in enumerate(encode(speech, turn, idx, mouth, expr)):
        img[h - ROWS:h, i * cw:(i + 1) * cw, :3] = 255 if b else 0
        if img.shape[2] == 4:
            img[h - ROWS:h, i * cw:(i + 1) * cw, 3] = 255


def decode(img: np.ndarray) -> dict | None:
    """Reads the strip from a decoded frame (H, W, 3 or 4, uint8, any RGB order) or (H, W) luma.
    Returns {speech, turn, idx, mouth, expr} or None when the strip is absent or its checksum fails."""
    h, w = img.shape[:2]
    cw = w // CELLS
    y = img[h - ROWS + 3:h - 3]
    if y.ndim == 3:
        y = y[..., :3].mean(axis=2)
    bits = []
    for i in range(CELLS):
        cell = y[:, i * cw + 3:(i + 1) * cw - 3]
        bits.append(1 if float(cell.mean()) > 127.5 else 0)
    if bits[0] != 1 or bits[1] != 0:
        return None

    def num(a: int, n: int) -> int:
        v = 0
        for b in bits[a:a + n]:
            v = (v << 1) | b
        return v

    speech, turn, idx, m, e, chk = bits[2], num(3, 8), num(11, 12), num(23, 3), num(26, 3), num(29, 3)
    if (speech + turn + idx + m + e) % 8 != chk:
        return None
    inv_m = {v: k for k, v in MOUTH_CODES.items()}
    inv_e = {v: k for k, v in EXPR_CODES.items()}
    return {"speech": bool(speech), "turn": turn, "idx": idx, "mouth": inv_m.get(m, "other"), "expr": inv_e.get(e, "")}
