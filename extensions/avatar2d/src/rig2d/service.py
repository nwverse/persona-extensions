#!/usr/bin/env python3
"""rig2d avatar service: a CPU-only 2D talking avatar with the current avatar service's HTTP and LiveKit behaviour.

It implements the realtime voice extension's generic avatar service (Persona docs/assistant/voice.md 5.13), so the
hub and the apps need no change:

* Contract service (generic dialect, docs/assistant/voice.md 5.13 in nwverse/persona): `POST /launch` (201 with
  `session_id` and `controls`), `DELETE /launch/<session_id>`, `GET /launch/poster` (PNG, strong ETag, 304), `GET
  /health`; a bearer key on all but /health; max sessions; avatar_id check. As a Persona extension it listens on
  loopback (default 127.0.0.1:18790) with a key it generates in its data dir; standalone it takes --port/--key-file
  like the GPU service.
* LiveKit avatar participant protocol through LiveKit's own avatar code (rig2d/lkavatar.py, vendored unmodified from
  livekit-agents 1.9.1): `lk.audio_stream` in, `lk.clear_buffer`, `lk.playback_started`
  / `lk.playback_finished`, `avatar_audio` + `avatar_video` published on the agent's behalf through the AV synchronizer.
* Avatar controls v1: `persona.avatar.expression` / `persona.avatar.variant` RPCs from the agent,
  anchored to the reply audio the hub had sent when the message arrived (a byte tap on the FFI events), rate 10/s,
  `controls` in /launch and /health, the current variant persisted and followed by the poster.
* With --data-dir (the extension): character packs come from a store in the data dir (rig2d/store.py), the active one
  is switched without a restart (new calls, or the running ones with when=now), and a management API runs on a unix
  socket the hub forwards (rig2d/mgmt.py).

Per video frame (40 ms at 25 fps) the reply's next 40 ms of 24 kHz PCM is analysed (energy/formant visemes, CPU), the
animator turns it plus idle motion, blinks, head turn and running expressions into a FrameState, the renderer draws it
(sprites + mesh warp, about a millisecond) and the frame goes out with exactly that audio slice. There is no chunking,
so a reply starts within a frame of its first audio.
"""
from __future__ import annotations

import argparse
import asyncio
import collections
import concurrent.futures
import hashlib
import hmac
import json
import logging
import math
import os
import secrets
import threading
import time
from dataclasses import dataclass, field

import numpy as np
from aiohttp import web
from livekit import rtc

from . import marker
from .lkavatar import AudioSegmentEnd, AvatarOptions, AvatarRunner, DataStreamAudioReceiver, VideoGenerator

import cv2  # noqa: E402  (after livekit: both may bundle libavdevice on macOS; an objc duplicate-class warning is harmless)

from .animator import Animator  # noqa: E402
from .frame import frame_rect, square_size  # noqa: E402
from .pack import load_pack  # noqa: E402
from .render import Renderer  # noqa: E402
from .state import FrameState  # noqa: E402
from .visemes import VisemeAnalyzer  # noqa: E402

log = logging.getLogger("rig2d")
SR = 24000  # the published audio rate; replies at other rates are resampled
CONTROL_METHODS = ("persona.avatar.expression", "persona.avatar.variant")
SIDES = (512, 720)  # square output sizes the quality setting chooses from, for calls that ask for no size
# The size a call usually asks for (voice's video.width x height; Muse-style 7:12 portrait): prepared at start-up and
# kept warm in every spare worker, so the first call at that size needs no new working copy.
DEFAULT_WH = (448, 768)
SIZE_MIN, SIZE_MAX = 64, 2048   # accepted video.width / video.height (multiples of 16 within)
# CPU budget. A call's whole CPU (render + visemes + RGBA->I420 + OpenH264 + Opus + WebRTC + Python, measured on the
# service's process tree by tools/loadtest.py) was 3.4x the start-up self-test's render time on an Apple M3 Pro and
# 4.9-5.1x on a Xeon Platinum 8260 (448x768 and 512x512, REPORT.zh.md), so a call's estimate is the self-test render
# time x STREAM_PER_RENDER (the Xeon's: the hub hosts are Linux x86 servers). Each call may use its share of the cores
# the service is given (--cpu-cores, default 2 = the extension's runtime.resources limit) over --max-sessions calls:
# 2 cores / 4 calls = 0.5 core = 20 ms per frame at 25 fps. Auto quality picks the largest square size within it;
# a size a call asks for (video.width x height) is scaled down to fit it.
STREAM_PER_RENDER = 5.0
SWAP_FADE_FRAMES = 8  # a pack switched during a call cross-fades over this many frames (when both are the same size)


class EvLog:
    """One JSON object per line, numbers and names only (never addresses, keys or text). Thread-safe."""

    def __init__(self, path: str):
        self.f = open(path, "a", buffering=1)
        self.lock = threading.Lock()

    def ev(self, kind: str, **kv):
        kv.update(t=time.time_ns(), ev=kind)
        line = json.dumps(kv) + "\n"
        with self.lock:
            self.f.write(line)


# ---------------------------------------------------------------- audio byte tap
class AudioTap:
    """Counts the agent's lk.audio_stream bytes in FFI arrival order and stamps each control RPC (and each
    lk.clear_buffer) with that count, so a control message lands where the reply's audio had got when it came.
    RPC requests and stream chunks share the reliable data channel, in order; the room's own handlers and the
    audio receiver see them later and in separate tasks, so the count has to be taken here.
    (Uses the livekit 1.2.1 FFI event queue; that version is pinned.)"""

    def __init__(self, agent_identity: str | None, methods: tuple[str, ...]):
        from livekit.rtc._ffi_client import FfiClient

        self.ffi = FfiClient.instance
        self.agent = agent_identity
        self.methods = set(methods) | {"lk.clear_buffer"}
        self.rx = 0
        self.handles: set[int] = set()
        self.stamps: dict[str, int] = {}
        self.waiters: dict[str, asyncio.Future] = {}
        self.clear_rx: list[int] = []
        self.q = self.ffi.queue.subscribe(filter_fn=self._want)
        self.task = asyncio.create_task(self._run())

    def _want(self, e) -> bool:
        w = e.WhichOneof("message")
        if w == "byte_stream_reader_event":
            return True  # which streams count is decided in _run, in order (a handle set here would race)
        if w == "rpc_method_invocation":
            return e.rpc_method_invocation.method in self.methods
        if w == "room_event":
            return e.room_event.WhichOneof("message") == "byte_stream_opened"
        return False

    async def _run(self):
        while True:
            e = await self.q.get()
            w = e.WhichOneof("message")
            if w == "room_event":
                o = e.room_event.byte_stream_opened
                if o.reader.info.topic == "lk.audio_stream" and (self.agent is None or
                                                                 o.participant_identity == self.agent):
                    self.handles.add(o.reader.handle.id)
            elif w == "byte_stream_reader_event":
                r = e.byte_stream_reader_event
                if r.reader_handle not in self.handles:
                    continue
                if r.WhichOneof("detail") == "chunk_received":
                    self.rx += len(r.chunk_received.content)
                elif r.WhichOneof("detail") == "eos":
                    self.handles.discard(r.reader_handle)
            elif w == "rpc_method_invocation":
                inv = e.rpc_method_invocation
                if inv.method == "lk.clear_buffer":
                    self.clear_rx.append(self.rx)
                else:
                    self.stamps[inv.request_id] = self.rx
                    f = self.waiters.pop(inv.request_id, None)
                    if f is not None and not f.done():
                        f.set_result(self.rx)

    async def stamp(self, request_id: str) -> int | None:
        if request_id in self.stamps:
            return self.stamps.pop(request_id)
        f = asyncio.get_running_loop().create_future()
        self.waiters[request_id] = f
        try:
            return await asyncio.wait_for(f, 0.5)
        except asyncio.TimeoutError:
            return None
        finally:
            self.waiters.pop(request_id, None)
            self.stamps.pop(request_id, None)

    def close(self):
        self.task.cancel()
        self.ffi.queue.unsubscribe(self.q)


# ---------------------------------------------------------------- packs prepared for rendering
def encode_png(rgba: np.ndarray) -> tuple[bytes, str, str]:
    """(PNG bytes, content type, strong ETag = quoted SHA-256 of the bytes)."""
    ok, png = cv2.imencode(".png", cv2.cvtColor(rgba, cv2.COLOR_RGBA2BGR))
    if not ok:
        raise RuntimeError("png encode failed")
    data = png.tobytes()
    return data, "image/png", '"' + hashlib.sha256(data).hexdigest() + '"'


def view_key(width: int | None = None, height: int | None = None, side: int | None = None) -> str:
    """The output size of a prepared pack as one string: "448x768" (exactly that size) or "s512" (square, at most
    512 and never larger than the pack's framing)."""
    return f"{int(width)}x{int(height)}" if width else f"s{int(side or 0)}"


def parse_view(view: str) -> tuple[int, int] | int:
    """(W, H) for "WxH", the side for "s<side>" (0: the framing's own size)."""
    if view.startswith("s"):
        return int(view[1:])
    w, h = view.split("x")
    return int(w), int(h)


class PackRuntime:
    """One pack prepared for drawing at one output size (a view, see view_key): the working copy (rig2d.frame picks
    the part of the canvas a picture of that aspect shows, rig2d.scale crops and scales it to exactly that size), the
    poster of each variant (its rest frame, pixel for pixel the first idle frame a session at this size shows) and the
    expressions it can show. Read-only once built, shared by every session that draws this pack at this size."""

    def __init__(self, pack_dir: str, view: str, cache_dir: str | None, fps: int, meta: dict | None = None):
        pack = load_pack(pack_dir)
        self.canvas = pack.size
        want = parse_view(view)
        if isinstance(want, tuple):
            frame, size = frame_rect(pack, want[0] / want[1]), want
        else:
            frame = frame_rect(pack, 1.0)
            s = square_size(frame, want or max(pack.size))
            size = (s, s)
        if frame != [0, 0, pack.size[0], pack.size[1]] or tuple(size) != tuple(pack.size):
            if not cache_dir:
                raise ValueError("a working copy of the pack is needed but there is no cache directory")
            from .scale import view_pack  # the frame cropped and scaled to the output size, cached on disk
            pack = view_pack(pack, frame, size, cache_dir)
        self.pack = pack
        self.dir = pack_dir
        self.view = view
        self.frame = frame
        self.w, self.h = pack.size
        self.side = max(pack.size)
        self.meta = dict(meta or {})
        self.id = self.meta.get("id") or pack.id
        r = Renderer(pack)
        self.posters = [encode_png(r.rest_frame(i)) for i in range(len(pack.variants))]
        self.expressions = Animator(pack, fps).supported_expressions()

    def variant_index(self, vid: str | None, default: int = 0) -> int:
        i = self.pack.variant_index(vid) if vid else -1
        return i if i >= 0 else default

    def controls(self, variant: int) -> dict:
        """What /launch and /health advertise (avatar controls v1) for this pack."""
        vs = self.pack.variants
        return {"version": 1, "expressions": list(self.expressions),
                "variants": [{"id": x["id"], "label": x.get("label", x["id"])} for x in vs],
                "variant": vs[max(0, min(variant, len(vs) - 1))]["id"]}


class Engine:
    """What the sessions of one process share: prepared packs, the render thread pool and CPU accounting."""

    def __init__(self, args):
        self.args = args
        self.fps = int(args.fps)
        self.spf = SR // self.fps  # samples per video frame: 960 at 24 kHz / 25 fps
        # a call's CPU budget per frame: its share of --cpu-cores over --max-sessions calls (20 ms at 2 / 4, 25 fps)
        self.budget_ms = (float(getattr(args, "cpu_cores", 2.0)) * 1000.0 / self.fps
                          / max(1, int(getattr(args, "max_sessions", 4))))
        cv2.setNumThreads(1)  # parallelism comes from sessions, not from inside one frame
        try:  # a broken PNG in an upload is reported to the owner in plain words; OpenCV need not print it too
            cv2.utils.logging.setLogLevel(cv2.utils.logging.LOG_LEVEL_SILENT)
        except AttributeError:
            pass
        self.pool = concurrent.futures.ThreadPoolExecutor(max(1, args.render_threads), thread_name_prefix="render")
        self.lookahead = VisemeAnalyzer(sample_rate=SR, fps=self.fps, lead_ms=args.viseme_lead_ms).lookahead_samples()
        # scaled working copies of packs (rebuildable): the data dir's cache, or the log dir's when standalone
        self.cache_dir = os.path.join(getattr(args, "data_dir", "") or args.logdir, "cache", "scaled")
        self._runtimes: collections.OrderedDict[tuple, PackRuntime] = collections.OrderedDict()
        self._rt_lock = threading.Lock()
        # CPU accounting for measurements: thread CPU seconds spent in render (+ viseme analysis), frames
        self.cpu_lock = threading.Lock()
        self.cpu_render_s = 0.0
        self.cpu_visemes_s = 0.0
        self.frames = 0

    def runtime(self, pack_dir: str, view: str, meta: dict | None = None) -> PackRuntime:
        """The pack at pack_dir prepared at output size `view` (view_key); cached (a few at a time)."""
        try:
            stamp = os.stat(os.path.join(pack_dir, "pack.json")).st_mtime_ns  # a local pack may be edited in place
        except OSError:
            stamp = 0
        key = (os.path.realpath(pack_dir), view, stamp)
        with self._rt_lock:
            rt = self._runtimes.get(key)
            if rt is not None:
                self._runtimes.move_to_end(key)
                if meta:
                    rt.meta.update(meta)
                return rt
        rt = PackRuntime(pack_dir, view, self.cache_dir, self.fps, meta)
        with self._rt_lock:
            self._runtimes[key] = rt
            while len(self._runtimes) > 8:
                self._runtimes.popitem(last=False)
        return rt

    def account(self, render_s: float, visemes_s: float = 0.0) -> None:
        with self.cpu_lock:
            self.cpu_render_s += render_s
            self.cpu_visemes_s += visemes_s
            self.frames += 1

    def _render_ms(self, rt: PackRuntime, frames: int) -> float:
        """Thread CPU ms per frame for a short varied speaking sequence of rt on this thread: the best of three
        batches, so a hub that happens to be busy at start-up (cache and frequency contention inflate thread time
        too) does not shrink every call's size."""
        r = Renderer(rt.pack)
        anim = Animator(rt.pack, self.fps, seed=1)
        anim.reply_started()
        shapes = ("X", "A", "I", "U", "E", "O")
        for i in range(5):
            r.render(anim.step(shapes[i % 6], 0.5))
        best = math.inf
        n = max(1, frames // 3)
        for _ in range(3):
            t0 = time.thread_time()
            for i in range(n):
                r.render(anim.step(shapes[i % 6], 0.3 + 0.5 * (i % 3) / 2))
            best = min(best, (time.thread_time() - t0) * 1000 / n)
        return best

    def self_test(self, pack_dir: str, frames: int = 40) -> dict:
        """Auto quality: render a short varied sequence at each square output size and at DEFAULT_WH on one thread
        and estimate a stream's CPU per frame (render x STREAM_PER_RENDER for encode and the rest). The largest square
        size within the per-call budget is the pick for calls that ask for no size (never above the pack's framing);
        the DEFAULT_WH estimate per megapixel caps the sizes calls ask for (Worker.choose_view)."""
        budget = self.budget_ms
        out: dict = {"budget_ms": round(budget, 2), "sides": {}, "sizes": {}}
        pick = None
        for side in SIDES:
            rt = self.runtime(pack_dir, view_key(side=side))
            if rt.side < side and side != SIDES[0]:
                continue  # the pack's framing is smaller than this size: a square call never enlarges
            render_ms = self._render_ms(rt, frames)
            est = render_ms * STREAM_PER_RENDER
            out["sides"][str(rt.side)] = {"render_ms": round(render_ms, 3), "estimate_ms": round(est, 2)}
            if est <= budget or pick is None:
                pick = rt.side
        out["pick"] = pick
        rt = self.runtime(pack_dir, view_key(*DEFAULT_WH))
        render_ms = self._render_ms(rt, frames)
        est = render_ms * STREAM_PER_RENDER
        out["sizes"][rt.view] = {"render_ms": round(render_ms, 3), "estimate_ms": round(est, 2)}
        out["ms_per_mpx"] = round(est / (rt.w * rt.h / 1e6), 3)
        return out


# ---------------------------------------------------------------- one reply's audio
@dataclass
class Reply:
    turn: int
    s0: int                 # tap byte count where its lk.audio_stream starts
    bps: float              # stream bytes per published 24 kHz mono sample
    in_rate: int
    buf: np.ndarray = field(default_factory=lambda: np.zeros(SR * 4, np.int16))
    n: int = 0              # samples received (24 kHz mono)
    k: int = 0              # next frame index to render
    ended: bool = False
    s1: int | None = None   # tap byte count where it ends
    resampler: rtc.AudioResampler | None = None
    t_first_push: int = 0
    t_first_frame: int = 0
    lvl: list = field(default_factory=lambda: [0.0, 0, 0])  # sum of squares, peak, samples
    render_ms: list = field(default_factory=list)

    def append(self, pcm: np.ndarray) -> None:
        if not len(pcm):
            return
        need = self.n + len(pcm)
        if need > len(self.buf):
            nb = np.zeros(max(need, 2 * len(self.buf)), np.int16)
            nb[:self.n] = self.buf[:self.n]
            self.buf = nb
        self.buf[self.n:need] = pcm
        self.n = need
        x = pcm.astype(np.float64)
        self.lvl[0] += float(np.dot(x, x))
        self.lvl[1] = max(self.lvl[1], int(np.abs(x).max()))
        self.lvl[2] += len(pcm)


# ---------------------------------------------------------------- the VideoGenerator
class Rig2DVideoGenerator(VideoGenerator):
    BOUNDARY_S = 0.25  # how long a control message sent at rest waits for the reply it may precede (contract 3)

    def __init__(self, engine: Engine, rt: PackRuntime, ev: EvLog, sid: str, variant: int, marker_on: bool,
                 audio_lag_frames: int, seed: int | None = None):
        self.e = engine
        self.rt = rt
        self.ev = ev
        self.sid = sid
        self.marker = marker_on
        self.spf = engine.spf
        self.audio_lag_frames = audio_lag_frames
        self.anim = Animator(rt.pack, engine.fps, seed=seed, variant=variant)
        self.renderer = Renderer(rt.pack)
        self.fade: list | None = None  # [old renderer, old animator, frames left] while a pack swap cross-fades
        self.va = VisemeAnalyzer(sample_rate=SR, fps=engine.fps, lead_ms=engine.args.viseme_lead_ms)
        self.look = engine.lookahead
        self.replies: collections.deque[Reply] = collections.deque()
        self.history: collections.deque[Reply] = collections.deque(maxlen=4)  # recent replies, for anchors
        self.turn = 0
        self.epoch = 0
        self.pending_audio: collections.deque[rtc.AudioFrame] = collections.deque()
        self.emitting = False            # a reply's frames are being emitted (no idle frames until its end)
        self.wake = asyncio.Event()
        self.av_sync: rtc.AVSynchronizer | None = None  # set by the host to runner.av_sync
        self.flush_on_clear = True
        self.drain_ms = 100
        # control anchoring (tap byte space)
        self.tap: AudioTap | None = None
        self.rx_pushed = 0               # lk.audio_stream bytes pushed into this generator
        self.rx_offset = 0               # re-aligns rx_pushed with the tap after a clear dropped unread bytes
        self.pend_rx: list = []          # (anchor, cmd): its audio has not been pushed yet
        self.pend_frame: list = []       # (turn, k, cmd): waits for frame k of that reply
        self.pend_edge: list = []        # [anchor, cmd, deadline|None]: sent at rest where the audio ends
        # per-call numbers (stats/calls.jsonl; numbers and opaque ids only)
        self.stats = {"replies": 0, "clears": 0, "expr_rpc": 0, "expr_api": 0, "variant_rpc": 0, "swaps": 0,
                      "underruns": 0, "speech_frames": 0, "idle_frames": 0, "purged_idle": 0}
        self.render_ms: collections.deque[float] = collections.deque(maxlen=3000)
        self.t_first_video = 0
        self.in_underrun = False
        # The animator and the viseme analyser are only touched on the render thread: everything the event loop wants
        # to change (controls, clears, reply boundaries, pack swaps) is queued here and run before the next frame.
        self.inbox: collections.deque = collections.deque()

    def _later(self, fn) -> None:
        self.inbox.append(fn)

    def _drain(self) -> None:
        while self.inbox:
            self.inbox.popleft()()

    # -- VideoGenerator API ------------------------------------------------
    async def push_audio(self, frame: rtc.AudioFrame | AudioSegmentEnd) -> None:
        if isinstance(frame, AudioSegmentEnd):
            if frame.interrupted:
                return  # trailer of a cleared segment; clear_buffer already reset state
            r = self.replies[-1] if self.replies else None
            if r is not None and not r.ended:
                if r.resampler is not None:
                    for f in r.resampler.flush():
                        r.append(np.frombuffer(f.data, dtype=np.int16))
                r.ended = True
                r.s1 = self.rx_pushed + self.rx_offset
                self._log_turn_audio(r, False)
                self.ev.ev("seg_input_end", sid=self.sid, turn=r.turn, samples=int(r.n),
                           rx_pushed=r.s1, rx_tap=self.tap.rx if self.tap else None)
                self.wake.set()
            return
        data = frame.data
        nbytes = data.nbytes if isinstance(data, memoryview) else len(data)
        pcm = np.frombuffer(data, dtype=np.int16)
        ch = frame.num_channels
        if ch > 1:
            pcm = pcm.reshape(-1, ch).mean(axis=1).astype(np.int16)
        r = self.replies[-1] if self.replies else None
        if r is None or r.ended:
            self.turn += 1
            self.stats["replies"] += 1
            r = Reply(self.turn, self.rx_pushed + self.rx_offset, 2.0 * ch * frame.sample_rate / SR, frame.sample_rate)
            if frame.sample_rate != SR:
                r.resampler = rtc.AudioResampler(frame.sample_rate, SR, num_channels=1,
                                                 quality=rtc.AudioResamplerQuality.MEDIUM)
            r.t_first_push = time.time_ns()
            self.replies.append(r)
            self.history.append(r)
            if self.pend_edge:  # sent right before this reply's audio: start with its first frame
                near = lambda a: abs(a - r.s0) <= 4800  # noqa: E731  (~50 ms of 24 kHz PCM16 either way)
                self.pend_frame += [(r.turn, 0, c) for a, c, _ in self.pend_edge if near(a)]
                self.pend_edge = [x for x in self.pend_edge if not near(x[0])]
            self.ev.ev("seg_start", sid=self.sid, turn=r.turn, sr=frame.sample_rate, ch=ch)
        if r.resampler is not None:
            for f in r.resampler.push(rtc.AudioFrame(pcm.tobytes(), frame.sample_rate, 1, len(pcm))):
                r.append(np.frombuffer(f.data, dtype=np.int16))
        else:
            r.append(pcm)
        self.rx_pushed += nbytes
        if self.pend_rx:
            self._resolve_rx()
        self.wake.set()

    def _log_turn_audio(self, r: Reply, interrupted: bool):
        s, pk, n = r.lvl
        if n:
            self.ev.ev("turn_audio", sid=self.sid, turn=r.turn, samples=int(n), sr=SR, interrupted=interrupted,
                       rms_dbfs=round(float(10 * np.log10(s / n / 32768.0 ** 2 + 1e-12)), 1),
                       peak_dbfs=round(float(20 * np.log10(pk / 32768.0 + 1e-9)), 1))
        r.lvl = [0.0, 0, 0]

    async def clear_buffer(self) -> None:
        now = self.anim.n
        self.stats["clears"] += 1
        dropped = sum(max(0, -(-r.n // self.spf) - r.k) for r in self.replies)
        for r in self.replies:
            if not r.ended:
                self._log_turn_audio(r, True)
                r.ended = True
                r.s1 = self.rx_pushed + self.rx_offset
        self.epoch += 1
        self.replies.clear()
        self.pending_audio.clear()
        if self.emitting:
            self.emitting = False
            self._later(self.anim.reply_ended)
        # every byte that came before the clear belongs to the cleared replies: re-align the two counts
        if self.tap is not None and self.tap.clear_rx:
            self.rx_offset = self.tap.clear_rx[-1] - self.rx_pushed
        # controls: expressions anchored inside the cleared audio are dropped, variant switches happen now
        dropped_ctl = 0
        for cmd in [c for _, c in self.pend_rx] + [c for _, _, c in self.pend_frame] + [c for _, c, _ in self.pend_edge]:
            if cmd["kind"] == "variant":
                self._apply(cmd, now)
            else:
                dropped_ctl += 1
        self.pend_rx, self.pend_frame, self.pend_edge = [], [], []

        def _cut(at=now, n_pending=dropped_ctl):
            n = n_pending + self.anim.drop_after(at)
            self.anim.apply_pending_variants_now()
            if n:
                self.ev.ev("ctl_dropped", sid=self.sid, n=n)
        self._later(_cut)
        self.wake.set()
        flushed = 0.0
        if self.av_sync is not None and self.flush_on_clear:
            # drop what AVSynchronizer still holds (<= 100 ms audio, <= 2 video frames) so the old reply stops now;
            # AvatarRunner sends lk.playback_finished after this coroutine returns
            flushed = self.av_sync._audio_source.queued_duration
            await self.av_sync.clear_queue()
            if self.drain_ms > 0:
                # a frame AvatarRunner was already pushing can still land in the queue right after the flush; flush
                # once more, then let the encoder drain so lk.playback_finished really means the old reply is off
                await asyncio.sleep(0.01)
                await self.av_sync.clear_queue()
                await asyncio.sleep(max(0.0, self.drain_ms / 1000 - 0.01))
        self.ev.ev("clear", sid=self.sid, turn=self.turn, dropped_frames=dropped, flushed_audio_s=flushed)

    def __aiter__(self):
        return self._stream()

    # -- control messages ------------------------------------------------------
    def control(self, cmd: dict, anchor: int | None):
        """cmd: {"kind": "expression", name, intensity, duration_ms, direction, offset_ms} or
        {"kind": "variant", to, frames, offset_ms}; anchor: the tap's audio byte count at its arrival (None: now)."""
        pushed = self.rx_pushed + self.rx_offset
        if anchor is None:
            self._apply(cmd, self.anim.n)
        elif anchor > pushed:
            self.pend_rx.append((anchor, cmd))
        elif anchor == pushed and all(r.ended for r in self.replies):
            # right where the audio ends: if a reply starts there within BOUNDARY_S (once the speech queued now has
            # played), it starts on that reply's first frame; else when the avatar is at rest
            self.pend_edge.append([anchor, cmd, None])
        else:
            self._resolve_one(anchor, cmd)

    def _resolve_rx(self):
        pushed = self.rx_pushed + self.rx_offset
        keep = []
        for anchor, cmd in self.pend_rx:
            if anchor <= pushed:
                self._resolve_one(anchor, cmd)
            else:
                keep.append((anchor, cmd))
        self.pend_rx = keep

    def _resolve_one(self, anchor: int, cmd: dict):
        cur = self.replies[0] if self.replies else None
        for r in reversed(self.history):
            if r.s0 <= anchor and (r.s1 is None or anchor < r.s1):
                k = int((anchor - r.s0) / r.bps) // self.spf
                if any(r is q for q in self.replies) and (r is not cur or k >= r.k):
                    self.pend_frame.append((r.turn, k, cmd))  # that audio has not been rendered yet
                else:
                    self._apply(cmd, self.anim.n)             # already rendered or played: now
                return
        self._apply(cmd, self.anim.n)

    def _apply(self, cmd: dict, f: int):
        """Schedules cmd at render index f (+ its offset_ms) on the render thread."""
        f += int(round(cmd.get("offset_ms", 0) * self.e.fps / 1000))
        if cmd["kind"] == "expression":
            def run():
                self.anim.expression(cmd["name"], cmd.get("intensity", 0.6), cmd.get("duration_ms"), f,
                                     cmd.get("direction"))
                self.ev.ev("ctl_expression", sid=self.sid, name=cmd["name"], i=cmd.get("intensity"),
                           d=cmd.get("duration_ms"), start_in=f - self.anim.n)
        else:
            def run():
                self.anim.switch_variant(cmd["to"], f, cmd.get("frames", 10))
                self.ev.ev("ctl_variant", sid=self.sid, to=cmd["to"], start_in=f - self.anim.n)
        self._later(run)

    def _controls_for_frame(self, r: Reply):
        """Controls anchored at or before this reply frame start with it."""
        keep = []
        for t, k, cmd in self.pend_frame:
            if (t == r.turn and k <= r.k) or t < r.turn:
                self._apply(cmd, self.anim.n)
            else:
                keep.append((t, k, cmd))
        self.pend_frame = keep

    def _controls_at_rest(self):
        if not self.pend_edge:
            return
        now = time.monotonic()
        keep = []
        for x in self.pend_edge:
            if x[2] is None:
                x[2] = now + self.BOUNDARY_S  # the grace starts once the speech queued before it has been emitted
            if x[2] <= now:
                self._apply(x[1], self.anim.n)
            else:
                keep.append(x)
        self.pend_edge = keep

    # -- switching the pack during a call ----------------------------------------
    def swap(self, rt: PackRuntime, variant: int) -> None:
        """Draws another pack from the next frame on (PUT /active with when=now). Same output size: an 8-frame
        cross-fade; another size: a cut (the encoder restarts at a keyframe, which the hub's relay expects)."""
        def run():
            old_r, old_a = self.renderer, self.anim
            anim = Animator(rt.pack, self.e.fps, variant=variant)
            anim.n = old_a.n  # same timeline: scheduled controls keep their frame numbers
            if old_a.speaking:
                anim.reply_started()
            self.anim, self.renderer = anim, Renderer(rt.pack)
            self.fade = [old_r, old_a, SWAP_FADE_FRAMES] if (rt.w, rt.h) == (self.rt.w, self.rt.h) else None
            self.rt = rt
            self.stats["swaps"] += 1
            self.ev.ev("pack_swap", sid=self.sid, pack=rt.id, version=rt.meta.get("version"), fade=self.fade is not None)
        self._later(run)

    # -- rendering (runs on the engine's render threads) ------------------------
    def _draw(self, st: FrameState, mouth: str, level: float, speaking: bool) -> np.ndarray:
        img = self.renderer.render(st)
        if self.fade is not None:
            old_r, old_a, left = self.fade
            old = old_r.render(old_a.step(mouth, level) if speaking else old_a.step())
            w = 1.0 - left / (SWAP_FADE_FRAMES + 1)
            img = cv2.addWeighted(old, 1.0 - w, img, w, 0.0)
            self.fade = [old_r, old_a, left - 1] if left > 1 else None
        return img

    def _render_speech(self, r: Reply, k: int, final: bool) -> tuple[bytes, float]:
        t0 = time.thread_time()
        self._drain()  # first: a queued reply_ended of the reply before must not land after this reply_started
        if k == 0:
            self.va.reset_reply()
            self.anim.reply_started()
        vf = self.va.analyze(r.buf[:r.n], k, final=final)
        t1 = time.thread_time()
        st = self.anim.step(vf.shape, vf.level)
        img = self._draw(st, vf.shape, vf.level, True)
        if self.marker:
            marker.draw(img, True, r.turn, k, st.mouth, self.anim.top_expression)
        data = img.tobytes()
        t2 = time.thread_time()
        self.e.account(t2 - t1, t1 - t0)
        return data, (t2 - t0) * 1000

    def _render_idle(self) -> tuple[bytes, float]:
        t0 = time.thread_time()
        self._drain()
        st = self.anim.step()
        img = self._draw(st, "X", 0.0, False)
        if self.marker:
            marker.draw(img, False, self.turn, self.anim.n - 1, st.mouth, self.anim.top_expression)
        data = img.tobytes()
        dt = time.thread_time() - t0
        self.e.account(dt)
        return data, dt * 1000

    def _video(self, data: bytes) -> rtc.VideoFrame:
        if not self.t_first_video:
            self.t_first_video = time.time_ns()
        return rtc.VideoFrame(self.rt.w, self.rt.h, rtc.VideoBufferType.RGBA, data)

    def _purge_idle(self) -> int:
        """At a reply's first frame: drop the idle frames still waiting in the synchronizer's video queue, so the
        first speech frame goes out at the next frame tick instead of after them (they were never shown)."""
        q = self.av_sync._video_queue if self.av_sync is not None else None
        n = 0
        while q is not None and not q.empty():
            q.get_nowait()
            q.task_done()
            n += 1
        return n

    async def _stream(self):
        loop = asyncio.get_running_loop()
        while True:
            r = self.replies[0] if self.replies else None
            if r is not None:
                ready = (r.k + 1) * self.spf + self.look <= r.n or (r.ended and r.k * self.spf < r.n)
                if ready:
                    self.in_underrun = False
                    epoch = self.epoch
                    first = r.k == 0
                    if first:
                        self.emitting = True
                    self._controls_for_frame(r)
                    final = r.ended and (r.k + 1) * self.spf + self.look > r.n
                    data, ms = await loop.run_in_executor(self.e.pool, self._render_speech, r, r.k, final)
                    if epoch != self.epoch:
                        continue  # cleared while the frame was being drawn
                    a = r.buf[r.k * self.spf:(r.k + 1) * self.spf]
                    if len(a) < self.spf:  # the reply's last frame: pad to the full 40 ms
                        a = np.concatenate([a, np.zeros(self.spf - len(a), np.int16)])
                    af = rtc.AudioFrame(a.tobytes(), SR, 1, self.spf)
                    r.render_ms.append(ms)
                    self.render_ms.append(ms)
                    if first:
                        purged = self._purge_idle()
                        self.stats["purged_idle"] += purged
                        r.t_first_frame = time.time_ns()
                        self.ev.ev("first_speech_frame", sid=self.sid, turn=r.turn, purged_idle=purged,
                                   ms_from_push=(r.t_first_frame - r.t_first_push) / 1e6)
                    r.k += 1
                    self.stats["speech_frames"] += 1
                    yield self._video(data)
                    if epoch != self.epoch:
                        continue  # cleared while suspended in yield: do not touch the new state
                    self.pending_audio.append(af)
                    while len(self.pending_audio) > self.audio_lag_frames and epoch == self.epoch:
                        yield self.pending_audio.popleft()
                    continue
                if r.ended and r.k * self.spf >= r.n:
                    # the reply's last frame went out: its remaining audio, then the segment end
                    epoch = self.epoch
                    while self.pending_audio and epoch == self.epoch:
                        yield self.pending_audio.popleft()
                    if epoch != self.epoch:
                        continue
                    self.replies.popleft()
                    rm = sorted(r.render_ms) or [0.0]
                    self.ev.ev("seg_end_emitted", sid=self.sid, turn=r.turn, frames=r.k,
                               render_ms_p50=round(rm[len(rm) // 2], 3), render_ms_max=round(rm[-1], 3))
                    if not self.replies:
                        self.emitting = False
                        self._later(self.anim.reply_ended)
                    yield AudioSegmentEnd()
                    continue
                if r.k > 0:
                    # mid-reply underrun (audio slower than real time): wait for it instead of inserting idle frames
                    if not self.in_underrun:
                        self.in_underrun = True
                        self.stats["underruns"] += 1
                    self.wake.clear()
                    try:
                        await asyncio.wait_for(self.wake.wait(), 0.005)
                    except asyncio.TimeoutError:
                        pass
                    continue
            # at rest (or a reply whose first 40 ms + lookahead have not arrived yet): an idle frame, but only once the
            # synchronizer has room for it, so a reply that arrives meanwhile is not queued behind idle frames
            q = self.av_sync._video_queue if self.av_sync is not None else None
            if q is not None and q.full():
                self.wake.clear()
                try:
                    await asyncio.wait_for(self.wake.wait(), 0.01)
                except asyncio.TimeoutError:
                    pass
                continue
            self._controls_at_rest()
            data, ms = await loop.run_in_executor(self.e.pool, self._render_idle)
            self.render_ms.append(ms)
            self.stats["idle_frames"] += 1
            yield self._video(data)

    def call_stats(self) -> dict:
        rm = sorted(self.render_ms) or [0.0]
        p = lambda q: round(rm[min(len(rm) - 1, int(q * len(rm)))], 3)  # noqa: E731
        return dict(self.stats, render_ms_p50=p(0.5), render_ms_p95=p(0.95), pack=self.rt.id,
                    version=self.rt.meta.get("version"), size=[self.rt.w, self.rt.h])

    async def aclose(self):
        if self.tap is not None:
            self.tap.close()


# ---------------------------------------------------------------- sessions (run in this process)
class SessionHost:
    """Runs avatar sessions in this process (all of them with --procs 1, a share of them in a worker process).
    on_variant(pack_id, idx) is called when a session's persona.avatar.variant changes its variant; on_ended(sid,
    stats) when a session is over."""

    def __init__(self, args, engine: Engine, ev: EvLog, on_variant, on_ended):
        self.args = args
        self.engine = engine
        self.ev = ev
        self.on_variant = on_variant
        self.on_ended = on_ended
        self.sessions: dict[str, asyncio.Task] = {}
        self.gens: dict[str, Rig2DVideoGenerator] = {}
        self.stats_path = (os.path.join(args.data_dir, "stats", "calls.jsonl") if getattr(args, "data_dir", "")
                           else os.path.join(args.logdir, "calls.jsonl"))
        os.makedirs(os.path.dirname(self.stats_path), exist_ok=True)

    def start(self, sid: str, url: str, token: str, agent_identity: str | None, rt: PackRuntime, variant: int) -> None:
        self.sessions[sid] = asyncio.create_task(self.run_session(sid, url, token, agent_identity, rt, variant))

    def end(self, sid: str) -> bool:
        task = self.sessions.get(sid)
        if task is None:
            return False
        task.cancel()
        return True

    def swap_all(self, rt: PackRuntime, variant: int) -> int:
        """PUT /active with when=now: every running session switches to rt (at its own output size)."""
        n = 0
        for gen in list(self.gens.values()):
            r = rt if rt.view == gen.rt.view else self.engine.runtime(rt.dir, gen.rt.view, rt.meta)
            gen.swap(r, variant)
            n += 1
        return n

    def expression_all(self, cmd: dict) -> int:
        """POST /sessions/current/expression: starts now in every running session."""
        for gen in self.gens.values():
            gen.stats["expr_api"] += 1
            gen.control(dict(cmd, kind="expression"), None)
        return len(self.gens)

    def _register_controls(self, room: rtc.Room, gen: Rig2DVideoGenerator, sid: str, agent_identity: str | None):
        """persona.avatar.expression / persona.avatar.variant (contract: avatar controls v1)."""
        bucket = {"t": time.monotonic(), "tokens": 10.0}

        def allowed(data) -> str | None:
            if agent_identity is not None and data.caller_identity != agent_identity:
                return "not_allowed"
            now = time.monotonic()
            bucket["tokens"] = min(10.0, bucket["tokens"] + (now - bucket["t"]) * 10.0)
            bucket["t"] = now
            if bucket["tokens"] < 1.0:
                return "busy"
            bucket["tokens"] -= 1.0
            return None

        def num(body, key, lo, hi, default, cast=float):
            v = body.get(key, default)
            if v is None:
                return None
            if isinstance(v, bool) or not isinstance(v, (int, float)):
                raise ValueError(key)
            return cast(min(max(v, lo), hi))

        async def expression(data: rtc.RpcInvocationData) -> str:
            t0 = time.perf_counter()
            err = allowed(data)
            if err:
                return json.dumps({"ok": False, "error": err})
            try:
                body = json.loads(data.payload or "{}")
                if not isinstance(body, dict):
                    raise ValueError("body")
                name = body["name"]
                if not isinstance(name, str):
                    raise ValueError("name")
                intensity = num(body, "intensity", 0.0, 1.0, 0.6)
                dur = num(body, "duration_ms", 0, 10000, None, int)
                if dur is not None and 0 < dur < 300:
                    dur = 300
                offset = num(body, "offset_ms", 0, 30000, 0, int)
                direction = body.get("direction")
                direction = direction if direction in ("left", "right") else None
            except Exception:  # noqa: BLE001
                return json.dumps({"ok": False, "error": "bad_request"})
            if name != "neutral" and name not in gen.rt.expressions:
                self.ev.ev("ctl_refused", sid=sid, method="expression", error="unknown_expression")
                return json.dumps({"ok": False, "error": "unknown_expression"})
            if name == "blink":
                dur = None  # fixed (contract section 4)
            anchor = await gen.tap.stamp(data.request_id) if gen.tap else None
            gen.stats["expr_rpc"] += 1
            gen.control({"kind": "expression", "name": name, "intensity": intensity, "duration_ms": dur,
                         "direction": direction, "offset_ms": offset}, anchor)
            self.ev.ev("ctl_rpc", sid=sid, method="expression", name=name, anchor=anchor,
                       ms=round((time.perf_counter() - t0) * 1000, 3))
            return json.dumps({"ok": True})

        async def variant(data: rtc.RpcInvocationData) -> str:
            t0 = time.perf_counter()
            err = allowed(data)
            if err:
                return json.dumps({"ok": False, "error": err})
            try:
                body = json.loads(data.payload or "{}")
                if not isinstance(body, dict):
                    raise ValueError("body")
                vid = body["variant"]
                if not isinstance(vid, str):
                    raise ValueError("variant")
                trans = num(body, "transition_ms", 0, 2000, 400, int)
                offset = num(body, "offset_ms", 0, 30000, 0, int)
            except Exception:  # noqa: BLE001
                return json.dumps({"ok": False, "error": "bad_request"})
            rt = gen.rt
            idx = rt.pack.variant_index(vid)
            if idx < 0:
                self.ev.ev("ctl_refused", sid=sid, method="variant", error="unknown_variant")
                return json.dumps({"ok": False, "error": "unknown_variant"})
            anchor = await gen.tap.stamp(data.request_id) if gen.tap else None
            gen.stats["variant_rpc"] += 1
            gen.control({"kind": "variant", "to": idx, "frames": int(round(trans * self.engine.fps / 1000)),
                         "offset_ms": offset}, anchor)
            self.on_variant(rt.id, idx)  # the service's current variant: new sessions and the poster follow it
            self.ev.ev("ctl_rpc", sid=sid, method="variant", variant=vid, anchor=anchor,
                       ms=round((time.perf_counter() - t0) * 1000, 3))
            return json.dumps({"ok": True, "variant": vid, "poster": rt.posters[idx][2]})

        room.local_participant.register_rpc_method("persona.avatar.expression", expression)
        room.local_participant.register_rpc_method("persona.avatar.variant", variant)

    async def run_session(self, room_name: str, url: str, token: str, agent_identity: str | None, rt: PackRuntime,
                          variant: int):
        room = rtc.Room()
        sid = room_name
        t0 = time.time_ns()
        gen = None
        runner = None
        reason = "left"
        try:
            await room.connect(url, token)
            self.ev.ev("room_connected", sid=sid, ms=(time.time_ns() - t0) / 1e6)
            left = asyncio.Event()

            @room.on("participant_disconnected")
            def _on_left(p: rtc.RemoteParticipant):
                if agent_identity is None or p.identity == agent_identity:
                    left.set()

            @room.on("disconnected")
            def _on_disc(*_):
                left.set()

            audio_recv = DataStreamAudioReceiver(room, sender_identity=agent_identity,
                                                 frame_size_ms=self.args.audio_frame_ms)
            gen = Rig2DVideoGenerator(self.engine, rt, self.ev, sid, variant, self.args.marker,
                                      self.args.audio_lag_frames)
            self.gens[sid] = gen
            gen.tap = AudioTap(agent_identity, CONTROL_METHODS)
            self._register_controls(room, gen, sid, agent_identity)
            runner = AvatarRunner(
                room,
                audio_recv=audio_recv,
                video_gen=gen,
                options=AvatarOptions(video_width=rt.w, video_height=rt.h, video_fps=self.engine.fps,
                                      audio_sample_rate=SR, audio_channels=1),
            )
            _set_publish_options(runner, self.args)
            gen.av_sync = runner.av_sync
            gen.flush_on_clear = not self.args.no_flush_on_clear
            gen.drain_ms = self.args.clear_drain_ms
            await runner.start()
            self.ev.ev("runner_started", sid=sid, ms=(time.time_ns() - t0) / 1e6)
            await left.wait()
        except asyncio.CancelledError:
            reason = "ended"  # DELETE /launch/<sid>
        except Exception as e:  # noqa: BLE001
            reason = "error"
            log.exception("session %s failed", sid)
            self.ev.ev("session_error", sid=sid, err=type(e).__name__)
        finally:
            dur = (time.time_ns() - t0) / 1e9
            stats = {"call": hashlib.sha256(sid.encode()).hexdigest()[:12], "t": round(t0 / 1e9, 3),
                     "duration_s": round(dur, 2), "end": reason}
            if gen:
                st = gen.call_stats()
                frames = st["speech_frames"] + st["idle_frames"]
                stats.update(st, fps=round(frames / max(1e-3, (time.time_ns() - (gen.t_first_video or t0)) / 1e9), 2),
                             first_video_ms=round((gen.t_first_video - t0) / 1e6) if gen.t_first_video else None)
            self.ev.ev("session_closed", sid=sid, **{k: v for k, v in stats.items() if k != "call"})
            try:
                with open(self.stats_path, "a") as f:
                    f.write(json.dumps(stats) + "\n")
            except OSError:
                log.warning("could not write call stats")
            self.sessions.pop(sid, None)
            self.gens.pop(sid, None)
            # The slot is free before the LiveKit teardown: disconnecting a room can block this process for a minute
            # (livekit 1.2.1 FFI, seen with several rooms in one process). A worker process is killed by the dispatcher
            # when it has not exited 5 s after its session; in-process, the teardown gets at most 10 s.
            self.on_ended(sid, stats)

            async def teardown():
                if runner:
                    await runner.aclose()
                if gen:
                    await gen.aclose()
                await room.disconnect()
            try:
                await asyncio.wait_for(asyncio.shield(teardown()), 10.0)
            except asyncio.TimeoutError:
                log.warning("session %s: LiveKit teardown still running after 10 s", sid)
                self.ev.ev("teardown_slow", sid=sid)


# ---------------------------------------------------------------- worker processes: one session each
# Each session runs in a process of its own (a warm spare waits with the active pack loaded), so one call's LiveKit
# teardown, a crash or the GIL never touch another call. Messages on the pipe are dicts with a "cmd" key:
# dispatcher -> worker: warm, launch, end, swap, expression, stop; worker -> dispatcher: ready, ended, variant, stats
# ("died" is synthesised when the pipe breaks).
def _proc_main(args_dict: dict, conn, index: int, warm: dict | None = None) -> None:
    """A worker process: its own engine and one LiveKit session; commands from the dispatcher over a pipe."""
    args = argparse.Namespace(**args_dict)
    logging.basicConfig(level=logging.INFO, format=f"%(asctime)s %(levelname)s %(name)s[{index}] %(message)s")
    for noisy in ("livekit", "livekit.agents"):
        logging.getLogger(noisy).setLevel(logging.WARNING)

    async def amain():
        loop = asyncio.get_running_loop()
        ev = EvLog(os.path.join(args.logdir, "avatar_events.jsonl"))
        engine = Engine(args)
        host = SessionHost(args, engine, ev, lambda pid, idx: conn.send({"cmd": "variant", "pack": pid, "idx": idx}),
                           lambda sid, st: conn.send({"cmd": "ended", "sid": sid, "stats": st}))
        inbox: asyncio.Queue = asyncio.Queue()

        def readable():
            try:
                inbox.put_nowait(conn.recv())
            except (EOFError, OSError):
                loop.remove_reader(conn.fileno())
                inbox.put_nowait({"cmd": "stop"})

        loop.add_reader(conn.fileno(), readable)

        async def report():
            while True:
                await asyncio.sleep(2.0)
                with engine.cpu_lock:
                    try:
                        conn.send({"cmd": "stats", "frames": engine.frames, "render_s": engine.cpu_render_s,
                                   "visemes_s": engine.cpu_visemes_s})
                    except (OSError, EOFError):
                        return

        reporter = asyncio.create_task(report())
        # A warm spare pays its start-up before a call needs it: the LiveKit FFI (library load, runtime threads) and the
        # active pack prepared at the output size (posters, scaled working copy).
        from livekit.rtc._ffi_client import FfiClient
        FfiClient.instance  # noqa: B018  (initialises the FFI)
        if warm:
            for view in warm["views"]:
                await loop.run_in_executor(None, engine.runtime, warm["pack_dir"], view, warm["meta"])
        conn.send({"cmd": "ready", "pid": os.getpid()})
        while True:
            m = await inbox.get()
            cmd = m.get("cmd")
            try:
                if cmd == "warm":
                    for view in m["views"]:
                        await loop.run_in_executor(None, engine.runtime, m["pack_dir"], view, m["meta"])
                elif cmd == "launch":
                    rt = await loop.run_in_executor(None, engine.runtime, m["pack_dir"], m["view"], m["meta"])
                    host.start(m["sid"], m["url"], m["token"], m["agent"], rt, m["variant"])
                elif cmd == "end":
                    host.end(m["sid"])
                elif cmd == "swap":
                    host.swap_all(engine.runtime(m["pack_dir"], m["views"][0], m["meta"]), m["variant"])
                elif cmd == "expression":
                    host.expression_all(m["body"])
                elif cmd == "stop":
                    break
            except Exception:  # noqa: BLE001
                log.exception("worker command %s failed", cmd)
                if cmd == "launch":
                    conn.send({"cmd": "ended", "sid": m["sid"], "stats": {"end": "error"}})
        reporter.cancel()
        with engine.cpu_lock:
            try:
                conn.send({"cmd": "stats", "frames": engine.frames, "render_s": engine.cpu_render_s,
                           "visemes_s": engine.cpu_visemes_s})
            except (OSError, EOFError):
                pass  # the dispatcher is already gone (it is shutting down)
        for sid in list(host.sessions):
            host.end(sid)
        await asyncio.gather(*host.sessions.values(), return_exceptions=True)

    asyncio.run(amain())
    os._exit(0)  # do not wait for LiveKit's threads: the session is over and its stats are sent


class ProcHandle:
    """The dispatcher's end of one worker process."""

    def __init__(self, ctx, args, index: int, on_msg, warm: dict | None = None):
        parent, child = ctx.Pipe()
        self.index = index
        self.conn = parent
        self.stats = {"frames": 0, "render_s": 0.0, "visemes_s": 0.0}
        self.dead = False
        self.ready: asyncio.Future | None = None
        self.sid: str | None = None
        self.proc = ctx.Process(target=_proc_main, args=(vars(args), child, index, warm), daemon=True,
                                name=f"rig2d-worker-{index}")
        self.proc.start()
        child.close()
        self.on_msg = on_msg

    def attach(self, loop):
        def readable():
            try:
                m = self.conn.recv()
            except (EOFError, OSError):
                loop.remove_reader(self.conn.fileno())
                m = {"cmd": "died"}
            self.on_msg(self, m)
        loop.add_reader(self.conn.fileno(), readable)


# ---------------------------------------------------------------- the dispatcher and the service's state
class Worker:
    """The contract HTTP side (generic dialect, poster, health) and the service's state: which pack is active (the
    store's choice, or the pack_path setting, or the single --pack) and its current variant (persisted). Each session runs
    in a worker process of its own, taken from a small pool of warm spares (--spares); --inproc runs them in this process
    instead (one call at a time: LiveKit's teardown of one room can stall the others in the same process)."""

    def __init__(self, args):
        self.args = args
        os.makedirs(args.logdir, exist_ok=True)
        self.ev = EvLog(os.path.join(args.logdir, "avatar_events.jsonl"))
        self.engine = Engine(args)
        self.store = None
        if args.data_dir:
            from .store import PackStore
            self.store = PackStore(args.data_dir, local_path=args.pack_path or None)
            self.store.cleanup()  # staging older than 24 h, versions beyond the kept ones, leftovers of a crash
            if not args.pack_path and not self.store.packs():
                self.store.ensure_placeholder()  # something to draw until the owner imports a pack
        elif not args.pack:
            raise SystemExit("give --pack (standalone) or --data-dir (pack store)")
        self.state_file = args.state_file or os.path.join(args.data_dir or args.logdir, "local_state.json")
        self.local_variant = self._load_state().get("variant", "")
        self.key = self._service_key()
        self.active: dict = {}
        self.runtime: PackRuntime | None = None
        self.quality: dict = {}
        self.side = None          # the square size of calls that ask for no size
        self.view = ""            # view_key of that size
        self.wh_view = view_key(*DEFAULT_WH)
        self.refresh_active(initial=True)
        self.active_sessions: dict[str, ProcHandle | None] = {}  # session id -> the process running it (None: this one)
        self.procs: list[ProcHandle] = []      # every live worker process (sessions and spares)
        self.spares: list[ProcHandle] = []     # warm, waiting for a session
        self.cpu_done = {"frames": 0, "render_s": 0.0, "visemes_s": 0.0}  # from workers that have exited
        self.proc_seq = 0
        self.host: SessionHost | None = None
        if args.inproc:
            self.host = SessionHost(args, self.engine, self.ev, self._variant_changed,
                                    lambda sid, st: self.active_sessions.pop(sid, None))
        self.ready_at = time.time()
        rt = self.runtime
        self.ev.ev("engine_loaded", pack=rt.id, size=[rt.w, rt.h], variants=[v["id"] for v in rt.pack.variants],
                   expressions=rt.expressions, lookahead_samples=self.engine.lookahead, inproc=args.inproc,
                   quality=self.quality)
        log.info("pack %s (%dx%d canvas; square calls %dx%d, %s ready), %d variants, expressions %s, poster %s, %s, "
                 "quality %s", rt.id, rt.canvas[0], rt.canvas[1], rt.w, rt.h, self.wh_view, len(rt.pack.variants),
                 ",".join(rt.expressions), rt.posters[self.variant][2][1:17],
                 "in-process" if args.inproc else "a process per session",
                 json.dumps({k: self.quality.get(k) for k in ("sides", "sizes", "ms_per_mpx")}))

    # -- keys and state ---------------------------------------------------------------
    def _service_key(self) -> str:
        """The contract service's bearer key: --key-file (standalone, like the GPU service), else one generated once
        into <data>/keys/service.key (0600), else none (development only)."""
        if self.args.key_file:
            return open(self.args.key_file).read().strip()
        if not self.args.data_dir:
            return ""
        path = os.path.join(self.args.data_dir, "keys", "service.key")
        os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
        try:
            return open(path).read().strip()
        except FileNotFoundError:
            key = secrets.token_hex(32)
            fd = os.open(path + ".tmp", os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "w") as f:
                f.write(key + "\n")
            os.replace(path + ".tmp", path)
            return key

    def _load_state(self) -> dict:
        try:
            return json.load(open(self.state_file))
        except Exception:  # noqa: BLE001
            return {}

    def _save_local_variant(self, vid: str):
        self.local_variant = vid
        tmp = self.state_file + ".tmp"
        with open(tmp, "w") as f:
            json.dump({"variant": vid}, f)
        os.replace(tmp, self.state_file)

    def resolve_active(self) -> tuple[str, dict]:
        """(pack dir, meta) of the pack new sessions draw: the pack_path setting when given, else the store's active
        version, else the single --pack."""
        if self.args.pack_path:
            return self.args.pack_path, {"source": "local", "variant": self.local_variant}
        if self.store is not None:
            act = self.store.active()
            if act is None:
                pid = self.store.ensure_placeholder()
                self.store.set_active(pid)
                act = self.store.active()
            pid, version, pack_dir, variant = act
            return pack_dir, {"id": pid, "version": version, "source": "store", "variant": variant or ""}
        return self.args.pack, {"source": "single", "variant": self.local_variant}

    def refresh_active(self, initial: bool = False) -> PackRuntime:
        """Re-reads which pack is active and prepares it (new sessions and the poster use it at once; no restart)."""
        pack_dir, meta = self.resolve_active()
        if initial or not self.quality or self.quality.get("pack_dir") != os.path.realpath(pack_dir):
            q = self.args.quality
            self.quality = self.engine.self_test(pack_dir)  # also the per-pixel estimate that caps asked-for sizes
            if q == "auto":
                self.side = self.quality["pick"]
            else:
                self.quality["pick"], self.quality["fixed"] = int(q), True
                self.side = int(q)
            self.quality["pack_dir"] = os.path.realpath(pack_dir)
        self.view = view_key(side=self.side)
        rt = self.engine.runtime(pack_dir, self.view, meta)
        self.engine.runtime(pack_dir, self.wh_view, meta)   # the usual call size: ready before the first call
        self.active, self.runtime = meta, rt
        return rt

    def choose_view(self, video: dict) -> tuple[str, dict | None]:
        """The output size for a call's (or a poster request's) `video` object: video.width x video.height when both
        are given (whole multiples of 16, SIZE_MIN..SIZE_MAX, within the CPU budget), else square as before (our pick,
        or video.max_side when smaller). Returns (view_key, capped) where capped = {"from": [w, h], "reason": ...}
        says what was changed, or None."""
        w, h = video.get("width"), video.get("height")
        if w is None and h is None:
            wish = video.get("max_side")
            if isinstance(wish, int) and not isinstance(wish, bool) and 128 <= wish < (self.side or 0):
                return view_key(side=wish - wish % 2), None  # H.264 (I420) needs even sizes
            return self.view, None
        if not all(isinstance(v, int) and not isinstance(v, bool) for v in (w, h)) \
                or min(w, h) < SIZE_MIN:
            return self.view, {"from": [w, h], "reason": "invalid_size"}
        reasons = []
        W, H = w - w % 16, h - h % 16
        if (W, H) != (w, h):
            reasons.append("multiple_of_16")
        if max(W, H) > SIZE_MAX:
            f = SIZE_MAX / max(W, H)
            W, H = max(SIZE_MIN, int(W * f) // 16 * 16), max(SIZE_MIN, int(H * f) // 16 * 16)
            reasons.append("max_size")
        per = self.quality.get("ms_per_mpx")
        if per:
            est = per * W * H / 1e6
            budget = self.engine.budget_ms   # a call's share of the cores (0.5 core at 2 cores / 4 calls)
            if est > budget:
                f = math.sqrt(budget / est)
                W, H = max(SIZE_MIN, int(W * f) // 16 * 16), max(SIZE_MIN, int(H * f) // 16 * 16)
                reasons.append("cpu_budget")
        return view_key(W, H), ({"from": [w, h], "reason": "+".join(reasons)} if reasons else None)

    @property
    def variant(self) -> int:
        return self.runtime.variant_index(self.active.get("variant"))

    def _variant_changed(self, pack_id: str, idx: int):
        """A session's persona.avatar.variant: it becomes the current variant of that pack (contract section 5)."""
        rt = self.runtime
        if pack_id != rt.id:
            return
        vid = rt.pack.variants[idx]["id"]
        if vid == self.active.get("variant"):
            return
        try:
            if self.active.get("source") == "store":
                self.store.set_active(self.active["id"], self.active.get("version"), vid)
            else:
                self._save_local_variant(vid)
        except OSError:
            log.exception("could not save the current variant")
        self.active["variant"] = vid

    # -- management actions (rig2d/mgmt.py) ------------------------------------------------
    def switch(self, when: str) -> dict:
        """After the store's active choice changed: new sessions draw it at once; with when=now the running ones too."""
        rt = self.refresh_active()
        n = 0
        for ph in self.spares:  # spares load the new pack now, so the next call starts as fast as before
            self._send(ph, {"cmd": "warm", "pack_dir": rt.dir, "views": [self.view, self.wh_view], "meta": rt.meta})
        if when == "now":
            if self.host is not None:
                n = self.host.swap_all(rt, self.variant)
            else:
                for ph in self.procs:
                    if ph.sid is not None:
                        self._send(ph, {"cmd": "swap", "pack_dir": rt.dir, "views": [self.view], "meta": rt.meta,
                                        "variant": self.variant})
                        n += 1
        self.ev.ev("active_changed", pack=rt.id, version=rt.meta.get("version"), when=when, sessions_switched=n)
        return {"pack": rt.id, "version": rt.meta.get("version"), "variant": self.active.get("variant") or None,
                "sessions_switched": n, "poster": rt.posters[self.variant][2]}

    def expression_now(self, body: dict) -> int:
        if self.host is not None:
            return self.host.expression_all(body)
        n = 0
        for ph in self.procs:
            if ph.sid is not None:
                self._send(ph, {"cmd": "expression", "body": body})
                n += 1
        return n

    # -- worker processes ------------------------------------------------------------------
    def _send(self, ph: ProcHandle, m: dict) -> None:
        try:
            ph.conn.send(m)
        except (OSError, ValueError):
            pass  # the process is gone; its "died" message tidies up

    def _spawn(self) -> ProcHandle:
        import multiprocessing as mp

        ctx = mp.get_context("spawn")  # never fork a process that holds the LiveKit FFI's threads
        rt = self.runtime
        self.proc_seq += 1
        ph = ProcHandle(ctx, self.args, self.proc_seq, self._on_proc_msg,
                        {"pack_dir": rt.dir, "views": [self.view, self.wh_view], "meta": rt.meta})
        ph.ready = asyncio.get_running_loop().create_future()
        ph.attach(asyncio.get_running_loop())
        self.procs.append(ph)
        return ph

    def _replenish(self) -> None:
        """Keeps --spares warm worker processes, within max_sessions + spares processes in all."""
        while (len(self.spares) < self.args.spares
               and len(self.procs) < self.args.max_sessions + self.args.spares):
            self.spares.append(self._spawn())

    async def start_procs(self):
        if self.host is not None:
            return
        self._replenish()
        await asyncio.gather(*(p.ready for p in self.spares), return_exceptions=True)
        log.info("%d warm worker process(es) ready", sum(1 for p in self.spares if p.ready.done()
                                                         and not p.ready.exception()))

    def _retire(self, ph: ProcHandle) -> None:
        """After its session: ask the worker to exit, and kill it when LiveKit's teardown keeps it alive (5 s)."""
        self._send(ph, {"cmd": "stop"})

        def kill():
            if ph.proc.is_alive():
                log.warning("worker %d did not exit after its session; killing it", ph.index)
                self.ev.ev("worker_killed", proc=ph.index)
                ph.proc.kill()
        asyncio.get_running_loop().call_later(5.0, kill)

    def _on_proc_msg(self, ph: ProcHandle, m: dict):
        cmd = m.get("cmd")
        if cmd == "ready":
            if ph.ready is not None and not ph.ready.done():
                ph.ready.set_result(m.get("pid"))
        elif cmd == "ended":
            if self.active_sessions.get(m["sid"]) is ph:
                self.active_sessions.pop(m["sid"], None)
            if ph.sid == m["sid"]:
                ph.sid = None
                self._retire(ph)
        elif cmd == "variant":
            self._variant_changed(m["pack"], m["idx"])
        elif cmd == "stats":
            ph.stats = {k: m[k] for k in ("frames", "render_s", "visemes_s")}
        elif cmd == "died":
            if ph in self.procs:
                self.procs.remove(ph)
            if ph in self.spares:
                self.spares.remove(ph)
            for k in self.cpu_done:
                self.cpu_done[k] += ph.stats[k]
            if ph.sid is not None:
                log.error("worker %d died during its session", ph.index)
                self.ev.ev("worker_died", proc=ph.index)
                self.active_sessions.pop(ph.sid, None)
                ph.sid = None
            ph.dead = True
            if ph.ready is not None and not ph.ready.done():
                ph.ready.set_exception(RuntimeError(f"worker process {ph.index} failed to start"))
            self._replenish()

    async def _start_in(self, ph: ProcHandle, msg: dict) -> None:
        """Sends the launch once the worker is ready (a spare already is; a cold one takes a second or two)."""
        try:
            await ph.ready
        except Exception:  # noqa: BLE001
            self.active_sessions.pop(msg["sid"], None)
            return
        self._send(ph, msg)

    # -- contract HTTP -----------------------------------------------------------------------
    def _authorized(self, req: web.Request) -> bool:
        if not self.key:
            return True
        got = req.headers.get("Authorization", "")
        return hmac.compare_digest(got.encode(), ("Bearer " + self.key).encode())

    def _runtime_for(self, avatar_id: str) -> PackRuntime | None:
        """avatar_id empty or the service's own id: the active pack; another installed pack's id: that pack."""
        rt = self.runtime
        if not avatar_id or avatar_id in (rt.id, self.args.avatar_id):
            return rt
        if self.store is not None:
            for p in self.store.packs():
                if p["id"] == avatar_id:
                    return self.engine.runtime(self.store.pack_dir(avatar_id), self.view,
                                               {"id": avatar_id, "version": p.get("version"), "source": "store",
                                                "variant": ""})
        return None

    async def launch(self, req: web.Request):
        if not self._authorized(req):
            self.ev.ev("launch_refused", reason="auth")
            return web.json_response({"error": "unauthorized"}, status=401)
        try:
            body = await req.json()
            room_name, url, token = body["room_name"], body["url"], body["token"]
            if not all(isinstance(x, str) and x for x in (room_name, url, token)):
                raise ValueError("fields")
        except Exception:  # noqa: BLE001
            return web.json_response({"error": "bad request"}, status=400)
        avatar_id = body.get("avatar_id") if isinstance(body.get("avatar_id"), str) else ""
        rt = self._runtime_for(avatar_id)
        if rt is None:
            return web.json_response({"error": "unknown avatar_id"}, status=404)
        if room_name in self.active_sessions:
            return web.json_response({"error": "exists"}, status=409)
        if len(self.active_sessions) >= self.args.max_sessions:
            self.ev.ev("launch_refused", reason="full", sessions=len(self.active_sessions))
            return web.json_response({"error": "busy"}, status=503)
        variant = self.variant if rt is self.runtime else 0
        if isinstance(body.get("variant"), str):
            variant = rt.variant_index(body["variant"], variant)  # unknown or absent: the current one; never fails
        # The picture size: video.width x video.height exactly when given (portrait calls, e.g. 448x768), capped to
        # what the CPU budget allows; otherwise square as before (video.max_side a wish, never above our pick).
        video = body.get("video") if isinstance(body.get("video"), dict) else {}
        view, capped = self.choose_view(video)
        if view != rt.view:
            rt = await asyncio.get_running_loop().run_in_executor(None, self.engine.runtime, rt.dir, view, rt.meta)
        agent = body.get("agent_identity") if isinstance(body.get("agent_identity"), str) else None
        self.ev.ev("launch", sid=room_name, pack=rt.id, size=[rt.w, rt.h], frame=rt.frame,
                   variant=rt.pack.variants[variant]["id"], audio=body.get("audio"), video=video or None,
                   capped=capped)
        if capped:
            log.info("call %s asked for %s, sends %dx%d (%s)", room_name, capped["from"], rt.w, rt.h, capped["reason"])
        if self.host is not None:
            self.active_sessions[room_name] = None
            self.host.start(room_name, url, token, agent, rt, variant)
        else:
            ready = [p for p in self.spares if p.ready.done() and not p.ready.exception()]
            ph = ready[0] if ready else (self.spares[0] if self.spares else self._spawn())
            if ph in self.spares:
                self.spares.remove(ph)
            ph.sid = room_name
            self.active_sessions[room_name] = ph
            asyncio.ensure_future(self._start_in(ph, {
                "cmd": "launch", "sid": room_name, "url": url, "token": token, "agent": agent, "pack_dir": rt.dir,
                "view": rt.view, "meta": rt.meta, "variant": variant}))
            self._replenish()
        answer_video: dict = {"width": rt.w, "height": rt.h}
        if capped:
            answer_video["capped"] = capped
        return web.json_response({"session_id": room_name, "controls": rt.controls(variant), "video": answer_video},
                                 status=201)

    async def end(self, req: web.Request):
        if not self._authorized(req):
            return web.json_response({"error": "unauthorized"}, status=401)
        sid = req.match_info["sid"]
        if sid not in self.active_sessions:
            return web.json_response({"error": "not found"}, status=404)
        self.ev.ev("end_requested", sid=sid)
        ph = self.active_sessions[sid]
        if ph is None:
            self.host.end(sid)
        else:
            self._send(ph, {"cmd": "end", "sid": sid})
        return web.json_response({"session_id": sid, "ended": True})

    def poster(self) -> tuple[bytes, str, str]:
        return self.runtime.posters[self.variant]

    async def poster_get(self, req: web.Request):
        """GET <avatar_url>/poster (voice.md 5.13 "Poster", avatar controls v1): the active pack's current variant at rest,
        behind the same bearer check as POST /launch; ?avatar_id= naming another pack shows that pack, an unknown one
        is 404. Strong ETag from the bytes; If-None-Match naming it is 304."""
        if not self._authorized(req):
            return web.json_response({"error": "unauthorized"}, status=401)
        rt = self._runtime_for(req.query.get("avatar_id", ""))
        if rt is None:
            return web.json_response({"error": "no poster"}, status=404)
        current = rt is self.runtime
        # ?width=&height=: the poster of a call of that size (same framing and size as its video); else square
        q = {}
        for k in ("width", "height"):
            v = req.query.get(k)
            if v is not None:
                q[k] = int(v) if v.isdigit() and len(v) <= 5 else v
        view, capped = self.choose_view(q) if q else (rt.view, None)
        if view != rt.view:
            rt = await asyncio.get_running_loop().run_in_executor(None, self.engine.runtime, rt.dir, view, rt.meta)
        body, ctype, etag = rt.posters[self.variant if current else 0]
        hdrs = {"ETag": etag, "Cache-Control": "private, no-cache", "X-Content-Type-Options": "nosniff",
                "X-Avatar-Size": f"{rt.w}x{rt.h}"}
        inm = [t.strip() for t in req.headers.get("If-None-Match", "").split(",")]
        if "*" in inm or etag in inm or "W/" + etag in inm:
            return web.Response(status=304, headers=hdrs)
        return web.Response(body=body, content_type=ctype, headers=hdrs)

    def cpu(self) -> dict:
        if self.host is None:
            frames = self.cpu_done["frames"] + sum(p.stats["frames"] for p in self.procs)
            render_s = self.cpu_done["render_s"] + sum(p.stats["render_s"] for p in self.procs)
            visemes_s = self.cpu_done["visemes_s"] + sum(p.stats["visemes_s"] for p in self.procs)
        else:
            e = self.engine
            frames, render_s, visemes_s = e.frames, e.cpu_render_s, e.cpu_visemes_s
        return {"frames": frames, "render_ms_avg": round(1000 * render_s / frames, 3) if frames else None,
                "visemes_ms_avg": round(1000 * visemes_s / frames, 3) if frames else None}

    async def health(self, _req):
        rt = self.runtime
        return web.json_response({
            "sessions": len(self.active_sessions), "max_sessions": self.args.max_sessions, "model": "rig2d",
            "avatar_id": self.args.avatar_id or rt.id, "marker": bool(self.args.marker), "pid": os.getpid(),
            "up_s": round(time.time() - self.ready_at, 1), "renderer": "rig2d-cpu",
            "controls": rt.controls(self.variant),
            "pack": {"id": rt.id, "version": rt.meta.get("version"), "canvas": list(rt.canvas)},
            "video": {"square": [rt.w, rt.h], "default": list(DEFAULT_WH), "ms_per_mpx": self.quality.get("ms_per_mpx"),
                      "budget_ms": round(self.engine.budget_ms, 2)},
            "workers": len(self.procs), "cpu": self.cpu()})


def _set_publish_options(runner: AvatarRunner, args):
    """Same tracks, names and sources as AvatarRunner._publish_track; the video publish options are explicit (as in
    the avatar contract: H.264, max 25 fps, no simulcast, maintain frame rate) and the encoder is the CPU one by default
    (macOS would otherwise pick VideoToolbox, the hardware media engine)."""
    backend = {"software": rtc.VideoEncoderBackend.ENCODER_BACKEND_SOFTWARE,
               "auto": rtc.VideoEncoderBackend.ENCODER_BACKEND_AUTO}[args.encoder]
    vopts = rtc.TrackPublishOptions(
        source=rtc.TrackSource.SOURCE_CAMERA,
        video_codec=rtc.VideoCodec.H264,
        video_encoding=rtc.VideoEncoding(max_framerate=float(args.fps_cap), max_bitrate=int(args.vbitrate)),
        simulcast=False,
        degradation_preference=1,  # DEGRADATION_PREFERENCE_MAINTAIN_FRAMERATE
        video_encoder=backend,
    )

    async def _publish_track():
        async with runner._lock:
            await runner._room_connected_fut
            audio_track = rtc.LocalAudioTrack.create_audio_track("avatar_audio", runner._audio_source)
            runner._audio_publication = await runner._room.local_participant.publish_track(
                audio_track, rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE))
            await runner._audio_publication.wait_for_subscription()
            video_track = rtc.LocalVideoTrack.create_video_track("avatar_video", runner._video_source)
            runner._video_publication = await runner._room.local_participant.publish_track(video_track, vopts)

    runner._publish_track = _publish_track


def build_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(prog="python -m rig2d.service", description=__doc__.split("\n")[0])
    src = ap.add_argument_group("packs")
    src.add_argument("--pack", default="", help="standalone: the character pack directory (pack.json)")
    src.add_argument("--data-dir", default="", help="extension mode: data dir holding the pack store, keys and stats")
    src.add_argument("--pack-path", default="", help="with --data-dir: use this local pack directory instead of the store")
    net = ap.add_argument_group("contract service")
    net.add_argument("--listen", default="", help="host:port of the contract service (overrides --host/--port)")
    net.add_argument("--host", default="127.0.0.1")
    net.add_argument("--port", type=int, default=8790)
    net.add_argument("--key-file", default="", help="file holding the bearer key (default with --data-dir: generated)")
    net.add_argument("--mgmt-socket", default="", help="unix socket for the management API (the extension's HTTP)")
    ap.add_argument("--avatar-id", default="", help="an extra avatar id answered as the active pack (default: none)")
    ap.add_argument("--max-sessions", type=int, default=8)
    ap.add_argument("--cpu-cores", type=float, default=2.0,
                    help="cores the service may use in all (default 2, the extension's limit): each of --max-sessions "
                         "calls gets its share; sizes that do not fit are scaled down, auto quality picks within it")
    ap.add_argument("--logdir", default="logs")
    ap.add_argument("--state-file", default="", help="variant of a local/standalone pack (default <data or log dir>/local_state.json)")
    ap.add_argument("--fps", type=int, default=25)
    ap.add_argument("--fps-cap", type=float, default=25.0)
    ap.add_argument("--vbitrate", type=int, default=1_200_000)
    ap.add_argument("--quality", default="auto", choices=["auto", "512", "720"],
                    help="square size of calls that ask for no size (longest side); auto: the largest the start-up self-test fits in the budget")
    ap.add_argument("--encoder", default="software", choices=["software", "auto"],
                    help="H.264 encoder: software (OpenH264 on the CPU, default) or auto (libwebrtc's choice)")
    ap.add_argument("--audio-lag-frames", type=int, default=2,
                    help="push each frame's audio this many frames after its video (AV synchronizer queue offset)")
    ap.add_argument("--audio-frame-ms", type=int, default=20, help="DataStreamAudioReceiver frame size")
    ap.add_argument("--viseme-lead-ms", type=float, default=20.0, help="the mouth shows the sound this much ahead")
    ap.add_argument("--render-threads", type=int, default=2, help="render threads per process")
    ap.add_argument("--spares", type=int, default=1, help="warm worker processes waiting for the next session")
    ap.add_argument("--inproc", action="store_true",
                    help="run sessions in the dispatcher's process (debugging; one call at a time: LiveKit's teardown "
                         "of one room can stall the other rooms of the same process)")
    ap.add_argument("--no-flush-on-clear", action="store_true", help="do not flush AVSynchronizer queues on clear")
    ap.add_argument("--clear-drain-ms", type=int, default=100, help="hold lk.playback_finished until the old reply drained")
    ap.add_argument("--marker", action="store_true", help="measurement strip on every frame (rig2d/marker.py)")
    return ap


def main(argv: list[str] | None = None):
    args = build_parser().parse_args(argv)
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    for noisy in ("livekit", "livekit.agents"):
        logging.getLogger(noisy).setLevel(logging.WARNING)
    if args.listen:
        host, _, port = args.listen.rpartition(":")
        args.host, args.port = host.strip("[]") or "127.0.0.1", int(port)
    w = Worker(args)

    async def _amain():
        app = web.Application()
        app.router.add_post("/launch", w.launch)
        app.router.add_delete("/launch/{sid}", w.end)
        app.router.add_get("/launch/poster", w.poster_get)
        app.router.add_get("/health", w.health)
        await w.start_procs()
        runner = web.AppRunner(app)
        await runner.setup()
        await web.TCPSite(runner, args.host, args.port).start()
        log.info("contract service on %s:%d (key %s)", args.host, args.port, "on" if w.key else "OFF")
        if args.mgmt_socket:
            from .mgmt import start_mgmt
            await start_mgmt(w, args.mgmt_socket)
            log.info("management API on its unix socket")
        await asyncio.Event().wait()

    try:
        asyncio.run(_amain())
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
