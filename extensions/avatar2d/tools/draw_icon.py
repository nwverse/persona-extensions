#!/usr/bin/env python3
"""Draw assets/icon.png: the extension's original icon, abstract flat shapes only.

A rounded indigo square holding a pale rounded panel with two dots and a coral half-ellipse (a speaking mouth), and
three short bars on the right for sound. Drawn 4x larger and scaled down for smooth edges; 512x512 RGBA, transparent
outside the rounded square. Needs numpy and opencv (not the package's: this tool is not shipped).

    python3 tools/draw_icon.py assets/icon.png       (from extensions/avatar2d/)
"""
import sys

import cv2
import numpy as np

SIZE, SCALE = 512, 4
# Colours as RGB; converted to OpenCV's BGR below.
BACKGROUND = (61, 79, 170)
PANEL = (236, 240, 247)
INK = (34, 41, 66)
MOUTH = (240, 112, 92)
BARS = (164, 182, 246)


def bgra(rgb, alpha=255):
    r, g, b = rgb
    return (b, g, r, alpha)


def rounded_rect(img, x0, y0, x1, y1, radius, color):
    """A filled rectangle with round corners (coordinates in the large canvas)."""
    cv2.rectangle(img, (x0 + radius, y0), (x1 - radius, y1), color, -1, cv2.LINE_8)
    cv2.rectangle(img, (x0, y0 + radius), (x1, y1 - radius), color, -1, cv2.LINE_8)
    for cx, cy in ((x0 + radius, y0 + radius), (x1 - radius, y0 + radius), (x0 + radius, y1 - radius),
                   (x1 - radius, y1 - radius)):
        cv2.circle(img, (cx, cy), radius, color, -1, cv2.LINE_8)


def draw():
    s = SCALE
    big = np.zeros((SIZE * s, SIZE * s, 4), np.uint8)
    rounded_rect(big, 16 * s, 16 * s, 496 * s, 496 * s, 112 * s, bgra(BACKGROUND))
    rounded_rect(big, 92 * s, 104 * s, 372 * s, 408 * s, 88 * s, bgra(PANEL))
    for cx in (180, 284):
        cv2.circle(big, (cx * s, 232 * s), 26 * s, bgra(INK), -1, cv2.LINE_8)
    cv2.ellipse(big, (232 * s, 312 * s), (48 * s, 34 * s), 0, 0, 180, bgra(MOUTH), -1, cv2.LINE_8)
    cv2.line(big, (184 * s, 312 * s), (280 * s, 312 * s), bgra(MOUTH), 6 * s, cv2.LINE_8)
    for i, half in enumerate((34, 58, 34)):
        x = (404 + i * 30) * s
        cv2.line(big, (x, (256 - half) * s), (x, (256 + half) * s), bgra(BARS), 16 * s, cv2.LINE_8)
    # Scale down with premultiplied alpha, so the transparent corners leave no dark fringe on the edge.
    f = big.astype(np.float32)
    f[..., :3] *= f[..., 3:4] / 255.0
    small = cv2.resize(f, (SIZE, SIZE), interpolation=cv2.INTER_AREA)
    alpha = small[..., 3:4]
    small[..., :3] = np.where(alpha > 0, small[..., :3] * 255.0 / np.maximum(alpha, 1e-6), 0)
    return np.clip(np.rint(small), 0, 255).astype(np.uint8)


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else "assets/icon.png"
    if not cv2.imwrite(out, draw(), [cv2.IMWRITE_PNG_COMPRESSION, 9]):
        raise SystemExit("could not write " + out)


if __name__ == "__main__":
    main()
