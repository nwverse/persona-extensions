# Copyright 2023 LiveKit, Inc.
# SPDX-License-Identifier: Apache-2.0
#
# Vendored from livekit-agents 1.9.1 (https://github.com/livekit/agents, Apache License 2.0, see LICENSE.livekit-agents
# next to this file): the avatar side of the LiveKit avatar participant protocol, i.e. AvatarRunner,
# DataStreamAudioReceiver, the AudioReceiver/VideoGenerator interfaces and the few helpers they use (Chan,
# AudioByteStream, wait_for_participant, log_exceptions, cancel_and_wait).
#
# Why vendored: avatar services usually import these from livekit-agents, which also pulls in openai, PyAV,
# OpenTelemetry and a 94 MB local-inference wheel the avatar never uses. The code below is the same as 1.9.1 apart
# from imports, so the wire behaviour (lk.audio_stream in, lk.clear_buffer, lk.playback_started/finished, the AV
# synchronizer) is identical to livekit-agents 1.9.1's. Only the receiving side is kept; the agent-side DataStreamAudioOutput is
# not needed here.
from __future__ import annotations

import asyncio
import contextlib
import ctypes
import functools
import inspect
import json
import logging
import math
from abc import ABC, abstractmethod
from collections import deque
from collections.abc import AsyncIterator, Coroutine
from dataclasses import asdict, dataclass
from typing import Any, Callable, Generic, Literal, TypeVar, cast

from livekit import rtc

logger = logging.getLogger("livekit.agents")

RPC_CLEAR_BUFFER = "lk.clear_buffer"
RPC_PLAYBACK_FINISHED = "lk.playback_finished"
RPC_PLAYBACK_STARTED = "lk.playback_started"
AUDIO_STREAM_TOPIC = "lk.audio_stream"

# Fallback for the last segment: with no chunk or trailer for this long, assume the
# trailer was lost and end the segment. Generous — audio is pushed faster than realtime.
STREAM_IDLE_TIMEOUT = 10.0

T = TypeVar("T")
F = TypeVar("F", bound=Callable[..., Any])


# ---------------------------------------------------------------- utils (livekit/agents/utils)
def log_exceptions(msg: str = "", logger: logging.Logger = logging.getLogger()) -> Callable[[F], F]:  # noqa: B008
    def deco(fn: F) -> F:
        if inspect.iscoroutinefunction(fn):

            @functools.wraps(fn)
            async def async_fn_logs(*args: Any, **kwargs: Any) -> Any:
                try:
                    return await fn(*args, **kwargs)
                except Exception:
                    err = f"Error in {fn.__name__}"
                    if msg:
                        err += f" – {msg}"
                    logger.exception(err)
                    raise

            return cast(F, async_fn_logs)

        @functools.wraps(fn)
        def fn_logs(*args: Any, **kwargs: Any) -> Any:
            try:
                return fn(*args, **kwargs)
            except Exception:
                err = f"Error in {fn.__name__}"
                if msg:
                    err += f" – {msg}"
                logger.exception(err)
                raise

        return cast(F, fn_logs)

    return deco


async def cancel_and_wait(*futures: asyncio.Future[Any]) -> None:
    loop = asyncio.get_running_loop()
    waiters = []

    for fut in futures:
        waiter = loop.create_future()
        cb = functools.partial(_release_waiter, waiter)
        waiters.append((waiter, cb))
        fut.add_done_callback(cb)
        fut.cancel()

    try:
        for waiter, _ in waiters:
            await waiter
    finally:
        for i, fut in enumerate(futures):
            _, cb = waiters[i]
            fut.remove_done_callback(cb)


def _release_waiter(waiter: asyncio.Future[Any], *_: Any) -> None:
    if not waiter.done():
        waiter.set_result(None)


class ChanClosed(Exception):
    pass


class ChanFull(Exception):
    pass


class ChanEmpty(Exception):
    pass


class Chan(Generic[T]):
    """Based on asyncio.Queue (livekit/agents/utils/aio/channel.py)."""

    def __init__(self, maxsize: int = 0, loop: asyncio.AbstractEventLoop | None = None) -> None:
        self._loop = loop or asyncio.get_event_loop()
        self._maxsize = max(maxsize, 0)
        self._close_ev = asyncio.Event()
        self._closed = False
        self._gets: deque[asyncio.Future[T | None]] = deque()
        self._puts: deque[asyncio.Future[T | None]] = deque()
        self._queue: deque[T] = deque()

    def _wakeup_next(self, waiters: deque[asyncio.Future[T | None]]) -> None:
        while waiters:
            waiter = waiters.popleft()
            if not waiter.done():
                waiter.set_result(None)
                break

    async def send(self, value: T) -> None:
        while self.full() and not self._close_ev.is_set():
            p = self._loop.create_future()
            self._puts.append(p)
            try:
                await p
            except:  # noqa: E722
                p.cancel()
                with contextlib.suppress(ValueError):
                    self._puts.remove(p)
                if not self.full() and not p.cancelled():
                    self._wakeup_next(self._puts)
                raise
        self.send_nowait(value)

    def send_nowait(self, value: T) -> None:
        if self._close_ev.is_set():
            raise ChanClosed
        if self.full():
            raise ChanFull
        self._queue.append(value)
        self._wakeup_next(self._gets)

    async def recv(self) -> T:
        while self.empty() and not self._close_ev.is_set():
            g = self._loop.create_future()
            self._gets.append(g)
            try:
                await g
            except BaseException:
                g.cancel()
                with contextlib.suppress(ValueError):
                    self._gets.remove(g)
                if not self.empty() and not g.cancelled():
                    self._wakeup_next(self._gets)
                raise
        return self.recv_nowait()

    def recv_nowait(self) -> T:
        if self.empty():
            if self._close_ev.is_set():
                raise ChanClosed
            raise ChanEmpty
        item = self._queue.popleft()
        self._wakeup_next(self._puts)
        return item

    def close(self) -> None:
        self._closed = True
        self._close_ev.set()
        # waiters wake with no result and raise ChanClosed themselves: an error stored in
        # their future would hold the waiting frame through its traceback
        for waiter in (*self._puts, *self._gets):
            if not waiter.done():
                waiter.set_result(None)
        self._puts.clear()
        self._gets.clear()

    @property
    def closed(self) -> bool:
        return self._closed

    def qsize(self) -> int:
        return len(self._queue)

    def full(self) -> bool:
        if self._maxsize <= 0:
            return False
        return self.qsize() >= self._maxsize

    def empty(self) -> bool:
        return not self._queue

    def __aiter__(self) -> AsyncIterator[T]:
        return self

    async def __anext__(self) -> T:
        try:
            return await self.recv()
        except ChanClosed:
            raise StopAsyncIteration from None


class AudioByteStream:
    """Buffer and chunk audio byte data into fixed-size frames (livekit/agents/utils/audio.py, fixed mode)."""

    def __init__(self, sample_rate: int, num_channels: int, samples_per_channel: int | None = None) -> None:
        self._sample_rate = sample_rate
        self._num_channels = num_channels
        if samples_per_channel is None:
            samples_per_channel = sample_rate // 10  # 100ms by default
        self._bytes_per_sample = num_channels * ctypes.sizeof(ctypes.c_int16)
        self._target_bytes_per_frame = samples_per_channel * self._bytes_per_sample
        self._buf = bytearray()
        self._current_bytes_per_frame = self._target_bytes_per_frame

    def push(self, data: bytes | memoryview) -> list[rtc.AudioFrame]:
        self._buf.extend(data)
        frames = []
        while len(self._buf) >= self._current_bytes_per_frame:
            frame_data = self._buf[: self._current_bytes_per_frame]
            del self._buf[: self._current_bytes_per_frame]
            frames.append(rtc.AudioFrame(data=frame_data, sample_rate=self._sample_rate,
                                         num_channels=self._num_channels,
                                         samples_per_channel=len(frame_data) // self._bytes_per_sample))
        return frames

    def flush(self) -> list[rtc.AudioFrame]:
        if len(self._buf) == 0:
            return []
        remainder = len(self._buf) % self._bytes_per_sample
        complete_bytes = len(self._buf) - remainder
        if complete_bytes == 0:
            return []
        frames = [rtc.AudioFrame(data=self._buf[:complete_bytes], sample_rate=self._sample_rate,
                                 num_channels=self._num_channels,
                                 samples_per_channel=complete_bytes // self._bytes_per_sample)]
        del self._buf[:complete_bytes]
        return frames

    def clear(self) -> None:
        self._buf.clear()


async def wait_for_participant(room: rtc.Room, *, identity: str | None = None,
                               kind: list | int | None = None) -> rtc.Participant:
    """Returns a participant that matches the given identity (or kind); waits for it to join when needed."""
    if not room.isconnected():
        raise RuntimeError("room is not connected")

    fut = asyncio.Future[rtc.Participant]()

    def kind_match(p: rtc.Participant) -> bool:
        if kind is None:
            return True
        if isinstance(kind, list):
            return p.kind in kind
        return p.kind == kind

    def _on_participant_active(p: rtc.RemoteParticipant) -> None:
        if (identity is None or p.identity == identity) and kind_match(p):
            if not fut.done():
                fut.set_result(p)

    def _on_connection_state_changed(state: int) -> None:
        if state == rtc.ConnectionState.CONN_DISCONNECTED and not fut.done():
            fut.set_exception(RuntimeError("room disconnected while waiting for participant"))

    room.on("participant_active", _on_participant_active)
    room.on("connection_state_changed", _on_connection_state_changed)
    try:
        for p in room.remote_participants.values():
            if p.state == rtc.ParticipantState.PARTICIPANT_STATE_ACTIVE:
                _on_participant_active(p)
            if fut.done():
                break
        return await fut
    finally:
        room.off("participant_active", _on_participant_active)
        room.off("connection_state_changed", _on_connection_state_changed)


# ---------------------------------------------------------------- types (voice/avatar/_types.py, voice/io.py)
@dataclass
class AudioSegmentEnd:
    """End of an audio segment. interrupted records clear_buffer discard only, not transport truncation or a missing
    stream trailer."""

    interrupted: bool = False


@dataclass
class PlaybackFinishedEvent:
    playback_position: float
    """How much of the audio was played back"""
    interrupted: bool
    """Interrupted is True if playback was interrupted (clear_buffer() was called)"""
    synchronized_transcript: str | None = None
    """Transcript synced with playback (None: not synchronized with the playback)"""


@dataclass
class _PlaybackStartedEvent:
    pass


class AudioReceiver(ABC, rtc.EventEmitter[Literal["clear_buffer"]]):
    async def start(self) -> None:
        pass

    @abstractmethod
    def notify_playback_finished(self, playback_position: float,
                                 interrupted: bool) -> None | Coroutine[None, None, None]:
        """Notify the sender that playback has finished"""

    @abstractmethod
    def notify_playback_started(self) -> None | Coroutine[None, None, None]:
        """Notify the sender that playback has started"""

    @abstractmethod
    def __aiter__(self) -> AsyncIterator[rtc.AudioFrame | AudioSegmentEnd]:
        """Continuously stream out audio frames or AudioSegmentEnd when the stream ends"""

    async def aclose(self) -> None:
        pass


class VideoGenerator(ABC):
    @abstractmethod
    async def push_audio(self, frame: rtc.AudioFrame | AudioSegmentEnd) -> None:
        """Push an audio frame to the video generator"""

    @abstractmethod
    def clear_buffer(self) -> None | Coroutine[None, None, None]:
        """Clear the audio buffer, stopping audio playback immediately"""

    @abstractmethod
    def __aiter__(self) -> AsyncIterator[rtc.VideoFrame | rtc.AudioFrame | AudioSegmentEnd]:
        """Continuously stream out video and audio frames, or AudioSegmentEnd when the audio segment ends"""


# ---------------------------------------------------------------- DataStreamAudioReceiver (voice/avatar/_datastream_io.py)
class DataStreamAudioReceiver(AudioReceiver):
    """
    Audio receiver that receives streamed audio from a sender participant using LiveKit DataStream.
    If the sender_identity is provided, subscribe to the specified participant. If not provided,
    subscribe to the first agent participant in the room.
    """

    def __init__(self, room: rtc.Room, *, sender_identity: str | None = None, frame_size_ms: int | None = None,
                 rpc_max_retries: int = 3):
        super().__init__()
        self._room = room
        self._sender_identity = sender_identity
        self._remote_participant: rtc.RemoteParticipant | None = None
        self._frame_size_ms = frame_size_ms or 100

        self._stream_readers: list[rtc.ByteStreamReader] = []
        self._stream_reader_changed: asyncio.Event = asyncio.Event()
        self._data_ch = Chan[rtc.AudioFrame | AudioSegmentEnd]()

        self._current_reader: rtc.ByteStreamReader | None = None
        self._current_reader_cleared: bool = False
        # Set when the current reader's trailer no longer matters: a new stream header
        # arrived with a reader still open (the sender never overlaps streams, so the
        # trailer was lost — the "avatar stops receiving audio" wedge), or clear_buffer
        # discarded the segment. Ends the reader instead of blocking forever.
        self._current_reader_superseded: asyncio.Event = asyncio.Event()

        self._rpc_send_ch = Chan[PlaybackFinishedEvent | _PlaybackStartedEvent]()
        self._rpc_max_retries = rpc_max_retries

        self._main_atask: asyncio.Task | None = None
        self._exception: Exception | None = None
        self._closing: bool = False
        self._registered: bool = False

    async def start(self) -> None:
        # wait for the target participant or first agent participant to join
        self._remote_participant = await wait_for_participant(
            room=self._room,
            identity=self._sender_identity,
            kind=rtc.ParticipantKind.PARTICIPANT_KIND_AGENT if not self._sender_identity else None,
        )

        def _handle_clear_buffer(data: rtc.RpcInvocationData) -> str:
            assert self._remote_participant is not None
            if data.caller_identity != self._remote_participant.identity:
                logger.warning("clear buffer event received from unexpected participant",
                               extra={"caller_identity": data.caller_identity,
                                      "expected_identity": self._remote_participant.identity})
                return "reject"

            if self._current_reader:
                self._current_reader_cleared = True
                # post-clear data is discarded, so don't wait for a trailer that may be lost
                self._current_reader_superseded.set()

            # clear the audio internal buffer
            while not self._data_ch.empty():
                self._data_ch.recv_nowait()

            self.emit("clear_buffer")
            return "ok"

        def _handle_stream_received(reader: rtc.ByteStreamReader, remote_participant_id: str) -> None:
            if not self._remote_participant or remote_participant_id != self._remote_participant.identity:
                return

            self._stream_readers.append(reader)
            if self._current_reader is not None:
                # new segment started → the open reader's trailer is not coming
                self._current_reader_superseded.set()
            self._stream_reader_changed.set()

        # The stream topic permits one receiver per room. Claim it before the RPC.
        self._room.register_byte_stream_handler(AUDIO_STREAM_TOPIC, _handle_stream_received)
        try:
            self._room.local_participant.register_rpc_method(RPC_CLEAR_BUFFER, _handle_clear_buffer)
        except Exception:
            self._room.unregister_byte_stream_handler(AUDIO_STREAM_TOPIC)
            raise
        self._registered = True
        self._main_atask = asyncio.create_task(self._main_task())

    def notify_playback_finished(self, playback_position: float, interrupted: bool) -> None:
        self._rpc_send_ch.send_nowait(
            PlaybackFinishedEvent(playback_position=playback_position, interrupted=interrupted))

    def notify_playback_started(self) -> None:
        self._rpc_send_ch.send_nowait(_PlaybackStartedEvent())

    async def _main_task(self) -> None:
        tasks = [asyncio.create_task(self._recv_task()), asyncio.create_task(self._send_task())]
        try:
            await asyncio.gather(*tasks)
        except Exception as error:
            self._exception = error
        finally:
            self._rpc_send_ch.close()
            self._data_ch.close()
            await cancel_and_wait(*tasks)

    @log_exceptions(logger=logger)
    async def _send_task(self) -> None:
        async for event in self._rpc_send_ch:
            assert self._remote_participant is not None

            if isinstance(event, PlaybackFinishedEvent):
                method = RPC_PLAYBACK_FINISHED
                payload = json.dumps(asdict(event))
            else:
                method = RPC_PLAYBACK_STARTED
                payload = ""

            retry_count = 0
            while retry_count < self._rpc_max_retries:
                logger.debug(f"notifying {method}", extra={"payload": payload})
                try:
                    await self._room.local_participant.perform_rpc(
                        destination_identity=self._remote_participant.identity, method=method, payload=payload)
                    break
                except rtc.RpcError as e:
                    if e.code == rtc.RpcError.ErrorCode.UNSUPPORTED_METHOD:
                        # remote participant didn't register this method; skip retry
                        if method == RPC_PLAYBACK_STARTED:
                            logger.error("remote participant didn't register lk.playback_started RPC")
                            break

                    if retry_count == self._rpc_max_retries - 1:
                        logger.error(f"failed to call {method} after {retry_count + 1} retries", exc_info=e)
                        raise
                    retry_count += 1
                    logger.warning(f"failed to call {method}, retrying...")
                    await asyncio.sleep(0.1)

    @log_exceptions(logger=logger)
    async def _recv_task(self) -> None:
        while not self._data_ch.closed:
            await self._stream_reader_changed.wait()

            while self._stream_readers:
                self._current_reader = self._stream_readers.pop(0)
                self._current_reader_superseded.clear()

                if (not (attrs := self._current_reader.info.attributes) or "sample_rate" not in attrs
                        or "num_channels" not in attrs):
                    raise ValueError("sample_rate or num_channels not found in byte stream")

                sample_rate = int(attrs["sample_rate"])
                num_channels = int(attrs["num_channels"])
                bstream = AudioByteStream(sample_rate=sample_rate, num_channels=num_channels,
                                          samples_per_channel=int(math.ceil(sample_rate * self._frame_size_ms / 1000)))

                try:
                    async for data in self._iter_reader(self._current_reader):
                        if self._current_reader_cleared:
                            # ignore the rest data of the current reader if clear_buffer was called
                            while not self._data_ch.empty():
                                self._data_ch.recv_nowait()
                            bstream.clear()
                            break

                        for frame in bstream.push(data):
                            self._data_ch.send_nowait(frame)

                    if not self._current_reader_cleared:
                        for frame in bstream.flush():
                            self._data_ch.send_nowait(frame)

                    interrupted = self._current_reader_cleared
                    self._current_reader = None
                    self._current_reader_cleared = False
                    self._data_ch.send_nowait(AudioSegmentEnd(interrupted=interrupted))

                except ChanClosed:
                    if self._closing:
                        return
                    raise

            self._stream_reader_changed.clear()

    async def _iter_reader(self, reader: rtc.ByteStreamReader) -> AsyncIterator[bytes]:
        """Yield the reader's chunks, but end the segment if its trailer is lost.

        A queued chunk or trailer always wins the race, so a healthy segment is unchanged. The segment ends early only
        when the reader is superseded by a newer stream or a clear_buffer, or stays idle for STREAM_IDLE_TIMEOUT (the
        last-segment case).
        """
        superseded = asyncio.ensure_future(self._current_reader_superseded.wait())
        try:
            while True:
                next_chunk = asyncio.ensure_future(reader.__anext__())
                try:
                    done, _ = await asyncio.wait({next_chunk, superseded}, timeout=STREAM_IDLE_TIMEOUT,
                                                 return_when=asyncio.FIRST_COMPLETED)
                except asyncio.CancelledError:
                    next_chunk.cancel()
                    raise

                if next_chunk in done:
                    try:
                        yield next_chunk.result()
                    except StopAsyncIteration:
                        return
                    continue

                next_chunk.cancel()
                if self._current_reader_cleared:
                    # expected after clear_buffer: the rest of the stream is discarded anyway
                    logger.debug("audio stream ended early after clear_buffer",
                                 extra={"stream_id": reader.info.stream_id})
                    return
                reason = ("superseded by a newer stream" if superseded in done
                          else f"idle for {STREAM_IDLE_TIMEOUT:g}s")
                logger.warning("audio stream ended before its trailer arrived (%s)", reason,
                               extra={"stream_id": reader.info.stream_id})
                return
        finally:
            superseded.cancel()

    def __aiter__(self) -> AsyncIterator[rtc.AudioFrame | AudioSegmentEnd]:
        return self

    async def __anext__(self) -> rtc.AudioFrame | AudioSegmentEnd:
        try:
            return await self._data_ch.recv()
        except ChanClosed as e:
            if self._exception:
                raise self._exception from e
            raise StopAsyncIteration from None

    async def aclose(self) -> None:
        self._closing = True
        if self._registered:
            self._registered = False
            self._room.unregister_byte_stream_handler(AUDIO_STREAM_TOPIC)
            self._room.local_participant.unregister_rpc_method(RPC_CLEAR_BUFFER)
        self._rpc_send_ch.close()
        self._data_ch.close()
        self._stream_reader_changed.set()
        if self._main_atask:
            await cancel_and_wait(self._main_atask)


# ---------------------------------------------------------------- AvatarRunner (voice/avatar/_runner.py)
@dataclass
class AvatarOptions:
    video_width: int
    video_height: int
    video_fps: float
    audio_sample_rate: int
    audio_channels: int


class AvatarRunner:
    """Worker that generates synchronized avatar video based on received audio"""

    def __init__(self, room: rtc.Room, *, audio_recv: AudioReceiver, video_gen: VideoGenerator,
                 options: AvatarOptions, _queue_size_ms: int = 100, _lazy_publish: bool = True) -> None:
        self._room = room
        self._video_gen = video_gen
        self._options = options
        self._queue_size_ms = _queue_size_ms

        self._audio_recv = audio_recv
        self._playback_position = 0.0
        self._audio_playing = False
        self._tasks: set[asyncio.Task[Any]] = set()

        self._lock = asyncio.Lock()
        self._audio_publication: rtc.LocalTrackPublication | None = None
        self._video_publication: rtc.LocalTrackPublication | None = None
        self._lazy_publish = _lazy_publish

        # Audio/video sources
        self._audio_source = rtc.AudioSource(sample_rate=options.audio_sample_rate,
                                             num_channels=options.audio_channels, queue_size_ms=self._queue_size_ms)
        self._video_source = rtc.VideoSource(width=options.video_width, height=options.video_height)
        # AV synchronizer
        self._av_sync = rtc.AVSynchronizer(audio_source=self._audio_source, video_source=self._video_source,
                                           video_fps=options.video_fps, video_queue_size_ms=self._queue_size_ms)
        self._read_audio_atask: asyncio.Task[None] | None = None
        self._forward_video_atask: asyncio.Task[None] | None = None
        self._room_connected_fut = asyncio.Future[None]()

    @property
    def av_sync(self) -> rtc.AVSynchronizer:
        return self._av_sync

    async def start(self) -> None:
        """Start the worker"""
        # start audio receiver
        await self._audio_recv.start()
        self._audio_recv.on("clear_buffer", self._on_clear_buffer)

        self._room.on("connection_state_changed", self._on_connection_state_changed)
        if self._room.isconnected():
            self._room_connected_fut.set_result(None)

        if not self._lazy_publish:
            await self._publish_track()

        # start processing
        self._read_audio_atask = asyncio.create_task(self._read_audio())
        self._forward_video_atask = asyncio.create_task(self._forward_video())

    async def wait_for_complete(self) -> None:
        if not self._read_audio_atask or not self._forward_video_atask:
            raise RuntimeError("AvatarRunner not started")
        await asyncio.gather(self._read_audio_atask, self._forward_video_atask)

    async def _publish_track(self) -> None:
        async with self._lock:
            await self._room_connected_fut

            audio_track = rtc.LocalAudioTrack.create_audio_track("avatar_audio", self._audio_source)
            audio_options = rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE)
            self._audio_publication = await self._room.local_participant.publish_track(audio_track, audio_options)
            await self._audio_publication.wait_for_subscription()

            video_track = rtc.LocalVideoTrack.create_video_track("avatar_video", self._video_source)
            video_options = rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_CAMERA)
            self._video_publication = await self._room.local_participant.publish_track(video_track, video_options)

    @log_exceptions(logger=logger)
    async def _read_audio(self) -> None:
        async for frame in self._audio_recv:
            if not self._audio_playing and isinstance(frame, rtc.AudioFrame):
                self._audio_playing = True
            await self._video_gen.push_audio(frame)

    @log_exceptions(logger=logger)
    async def _forward_video(self) -> None:
        """Forward video to the room through the AV synchronizer"""
        async for frame in self._video_gen:
            if isinstance(frame, AudioSegmentEnd):
                # notify the agent that the audio has finished playing
                if self._audio_playing:
                    notify_task = self._audio_recv.notify_playback_finished(
                        playback_position=self._playback_position, interrupted=False)
                    self._audio_playing = False
                    self._playback_position = 0.0
                    if asyncio.iscoroutine(notify_task):
                        # avoid blocking the video forwarding
                        task = asyncio.create_task(notify_task)
                        self._tasks.add(task)
                        task.add_done_callback(self._tasks.discard)
                continue

            if not self._video_publication:
                await self._publish_track()

            await self._av_sync.push(frame)
            if isinstance(frame, rtc.AudioFrame):
                if self._playback_position == 0.0 and frame.duration > 0.0:
                    notify_task = self._audio_recv.notify_playback_started()
                    if asyncio.iscoroutine(notify_task):
                        task = asyncio.create_task(notify_task)
                        self._tasks.add(task)
                        task.add_done_callback(self._tasks.discard)

                self._playback_position += frame.duration

    def _on_clear_buffer(self) -> None:
        """Handle clearing the buffer and notify about interrupted playback"""

        @log_exceptions(logger=logger)
        async def _handle_clear_buffer(audio_playing: bool) -> None:
            clear_task = self._video_gen.clear_buffer()
            if asyncio.iscoroutine(clear_task):
                await clear_task

            if audio_playing:
                notify_task = self._audio_recv.notify_playback_finished(
                    playback_position=self._playback_position, interrupted=True)
                self._playback_position = 0.0
                if asyncio.iscoroutine(notify_task):
                    await notify_task

        task = asyncio.create_task(_handle_clear_buffer(self._audio_playing))
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)
        self._audio_playing = False

    def _on_connection_state_changed(self, _: rtc.ConnectionState) -> None:
        if self._room.isconnected() and not self._room_connected_fut.done():
            self._room_connected_fut.set_result(None)

    async def aclose(self) -> None:
        self._room.off("connection_state_changed", self._on_connection_state_changed)

        await self._audio_recv.aclose()
        if self._forward_video_atask:
            await cancel_and_wait(self._forward_video_atask)
        if self._read_audio_atask:
            await cancel_and_wait(self._read_audio_atask)
        await cancel_and_wait(*self._tasks)

        await self._av_sync.aclose()
        await self._audio_source.aclose()
        await self._video_source.aclose()
