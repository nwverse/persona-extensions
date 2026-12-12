"""FrameState: everything the renderer needs to draw one frame.

The animator (rig2d/animator.py) produces one FrameState per video frame; the renderer (rig2d/render.py) turns it into
pixels using only the pack's data. The renderer never keeps animation state between frames, so any frame can be drawn
from its FrameState alone (no drift, no accumulation).

Units and signs (canvas pixels, origin top-left, x right, y down):
- head_roll:  degrees, positive = the head rotates clockwise on screen, about the pack's neck pivot.
- head_pitch: pixels, positive = the face moves down (a nod), applied with the head weight.
- head_yaw:   -1..1, positive = the face turns toward the viewer's right; scaled by rig.head.turn_px (whole head)
              plus rig.head.face_turn_px (face region only, the parallax that reads as a turn).
- head_lift:  pixels, positive = the head moves up (surprised), applied with the head weight.
- shift:      (dx, dy) pixels, a small translation of the whole character (idle sway).
- breath:     -1..1, multiplied by rig.breath.amp_px: the chest rises (and the head rides on it) for positive values.
- gaze:       (x, y) in -1..1, x right, y down; scaled by the eye part's iris range (no effect without an iris).
"""
from __future__ import annotations

from dataclasses import dataclass, field

MOUTH_SHAPES = ("X", "A", "I", "U", "E", "O")  # required mouth shapes; X = closed
EYE_STATES = ("open", "half", "closed")         # required eye states


@dataclass
class FrameState:
    # eyes
    eyes: float = 0.0                  # lid closure 0 (open) .. 1 (closed); the renderer picks open / half / closed
    eye_open_state: str = "open"       # which sprite stands for "open" (e.g. "wide", "smile") when the pack has it
    gaze: tuple[float, float] = (0.0, 0.0)
    # mouth
    mouth: str = "X"                   # a key of parts.mouth.shapes (X A I U E O, or a pack extra such as "smile")
    # optional parts
    brows: str = ""                    # a key of parts.brows.states ("" = the pack's neutral / no brows drawn)
    overlays: dict[str, float] = field(default_factory=dict)  # overlay name -> alpha 0..1
    deform: dict[str, float] = field(default_factory=dict)    # deformer name -> weight (typically 0..1)
    # head and body motion
    head_roll: float = 0.0
    head_pitch: float = 0.0
    head_yaw: float = 0.0
    head_lift: float = 0.0
    shift: tuple[float, float] = (0.0, 0.0)
    breath: float = 0.0
    hair_lag: tuple[float, float] = (0.0, 0.0)  # extra displacement (px) of the rig's "hair" region (secondary motion)
    # appearance variant (cross-fade from variant to variant_to by variant_mix 0..1)
    variant: int = 0
    variant_to: int = -1
    variant_mix: float = 0.0

    def copy(self) -> "FrameState":
        return FrameState(**{k: (dict(v) if isinstance(v, dict) else v) for k, v in self.__dict__.items()})
