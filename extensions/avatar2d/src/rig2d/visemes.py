"""VisemeAnalyzer: streaming, real-time, CPU audio -> mouth shape (DESIGN.md section 6).

The service calls `analyze(pcm, k)` once per video frame k of a reply, in order, with the reply's 24 kHz int16 audio
received so far. Frame k shows the audio of samples [k*spf, (k+1)*spf); the analyzer looks at a short window centred a
little *after* that slice's centre (`lead_ms`), because lips move slightly before the sound they make, and needs only
`lookahead_samples()` (15 ms with the defaults) of audio beyond the slice, so it adds almost no latency.

Everything is computed online from the audio itself (no text, no phoneme timing), language-agnostic:

1. Activity gate, per 10 ms block (a 10 ms gate): block level in dBFS against an adaptive noise
   floor and a slowly tracked speech level, so quiet and loud TTS voices behave alike. A weighted blend of neighbouring
   blocks gives the frame's activity; "real silence" means no active block within -50 ms .. +15 ms of the analysis
   centre and closes the mouth at once. The zero padding before a reply's start and past its end counts as silence
   but never adapts the floor or the speech level, and the speech level learns only from unmistakable voice (periodic
   with the same period two frames running, above -50 dBFS), so steady noise or hum is never taken for speech, even by
   a fresh analyzer.
2. One 30 ms Hann window at the analysis centre, one 1024-point FFT. Its power spectrum gives the high-band energy
   ratio (fricatives), and the inverse FFT of only its 0-6 kHz bins gives the autocorrelation of the signal band-limited
   and resampled to 12 kHz in one step (an ideal anti-alias filter for free). From that autocorrelation: voicing (an
   autocorrelation peak at the pitch lags of 80-500 Hz, not the decay of low-pass noise or hum from the shortest lag,
   plus F0) and a 12th-order LPC model (pre-emphasis and a lag window applied analytically on the autocorrelation),
   whose poles give the formants F1, F2 (with a spectral-envelope peak fallback).
3. Vowel = the most likely of five Gaussian classes (A I U E O) in a speaker-normalised (log F1, log F2) space: the
   speaker's centre is learnt online (a prior-anchored mean of log formants over clear voiced frames, the prior
   chosen by the learnt F0 so female and male voices start near their own centre). Japanese/Chinese/English vowels
   map onto five visible mouth shapes, not phonemes: the classes are what the mouth looks like. A frame far from
   every class (a mis-picked formant) is not trusted and keeps the shapes already shown.
4. Closures (`_closure`): m, b, p (and n, d, t, k, g) close the mouth while the sound goes on or stops for a moment.
   Six 20 ms windows at a 10 ms hop measure the "oral" band 400-4000 Hz (F1 of open vowels, F2, F3); a drop of that
   band of 11-16 dB or more against the speaker's own vowels of the last 160 ms, held for ~30 ms, with no hiss and no
   front-vowel spectrum (i keeps a peak above 1.7 kHz), is a closure, and X then wins over the vowel classes. Being
   relative to the speaker's own recent vowels, it works for bright and dark voices alike (fixed spectral ratios alone
   did not: a nasal murmur can be as loud as the vowel around it). A weaker, absolute cue (`_nasality`: a murmur's
   extreme low-to-high spectral tilt) still helps with nasals after front vowels such as i and ü, whose own oral band
   is weak.
5. Other consonants: unvoiced hiss (high-band energy) -> a narrow I (teeth showing) at low openness, only from an open
   mouth. Openness comes from F1 (jaw opening) and loudness; quiet A/O read as E/U ("intensity scales
   the shape").
6. Temporal behaviour: class scores are blended with the previous frame's, a new shape must beat the shown one by a
   margin, and a shape, once shown, holds for at least 2 frames (no single-frame flicker) -- except that real silence
   closes the mouth immediately, and so does a clear closure once the mouth has been open for 2 frames (the open shape
   before it may then have shown for one frame; the mouth itself never opens or closes for a single frame). Openness
   and level are eased (fast attack, slower release), easing between peaks.

Cost: about 0.12 ms per frame on one thread (Apple M3 Pro); a fixed amount of audio is read per call, independent of
the reply's length. State: per-session slow adaptation (noise floor, speech level, F0, formant centre) survives
`reset_reply()`; per-reply smoothing does not. One analyzer per session; not thread-safe (call from one thread).
"""
from __future__ import annotations

import math
import time
from collections import deque
from dataclasses import dataclass, field

import numpy as np

SHAPES = ("X", "A", "I", "U", "E", "O")  # X = closed; the order of VisemeFrame.scores
VOWELS = ("A", "I", "U", "E", "O")

# Vowel classes as Gaussians in the speaker-normalised space (log F1 - speaker centre, log F2 - speaker centre): means
# and per-axis spreads. The centre is the speaker's mean over running speech (which sits lower in F1 than the mean of
# the five corner vowels, because reduced vowels and voiced consonants are close). Values: textbook formant tables
# (Hillenbrand et al. 1995 for English; Japanese and Mandarin vowel studies) re-expressed against that centre and
# fitted/checked on five local macOS TTS voices (leave-one-voice-out), then verified on ten held-out voices
# (tools/eval_visemes.py). U is broad in F2: it covers the rounded back /u/ of Mandarin and the fronted /ɯ/ of
# Japanese and /uː/ of English; E covers /e ɛ/; O covers /o ɔ/.
_MEAN = np.array([[+0.60, -0.10],    # A  open jaw, central
                  [-0.33, +0.47],    # I  close, front (spread lips)
                  [-0.25, -0.33],    # U  close, back (rounded)
                  [+0.18, +0.29],    # E  mid, front
                  [+0.21, -0.36]])   # O  mid, back (rounded)
_SD = np.array([[0.17, 0.16],
                [0.14, 0.12],
                [0.16, 0.38],
                [0.20, 0.13],
                [0.18, 0.20]])
_LOGDET = 2.0 * np.log(_SD).sum(axis=1)  # normalises the broad classes against the narrow ones

# Speaker-centre priors (Hz) for low (male) and high (female) voices, interpolated on log F0 between these pitches.
_PRIOR_F0 = (115.0, 210.0)
_PRIOR_F1 = (390.0, 470.0)
_PRIOR_F2 = (1390.0, 1720.0)


@dataclass(slots=True)
class VisemeFrame:
    """The analysis of one video frame."""
    shape: str = "X"           # one of SHAPES; X = closed (silence, closures)
    openness: float = 0.0      # 0..1 jaw opening (eased); 0 when closed
    level: float = 0.0         # 0..1 smoothed loudness relative to the speaker's speech level (for head motion); it
                               # falls to 0 in silence and in unvoiced sound that keeps the mouth closed (noise)
    voiced: bool = False       # the analysis window holds voiced speech
    f1: float = 0.0            # first formant, Hz (0 when unvoiced or not found)
    f2: float = 0.0            # second formant, Hz (0 when unvoiced or not found)
    scores: dict[str, float] = field(default_factory=dict)  # smoothed class scores over SHAPES (sum 1)
    ms: float = 0.0            # thread CPU time this analysis took, milliseconds


class VisemeAnalyzer:
    """Streaming audio -> mouth shape, one call per video frame. See the module docstring for the method.

    sample_rate: input rate (>= 16000; the service always uses 24000). fps: video frame rate; the audio slice of a
    frame is sample_rate // fps samples. lead_ms: the mouth shows the sound this much ahead of the slice's centre.
    """

    ORDER = 12            # LPC order at ~12 kHz: five formants up to 6 kHz plus one spare pole pair
    PREEMPH = 0.97        # pre-emphasis at 12 kHz (flattens the glottal tilt so poles follow formants, not the
                          # strong fundamental of high or breathy voices)
    LAG_WINDOW_HZ = 60.0  # Gaussian lag window: keeps LPC poles off single harmonics of high (female) voices
    F0_RANGE = (80.0, 500.0)
    F1_MAX = 1400.0       # highest plausible F1 (Hz): the very open /a/ of high female voices reaches 1200-1300
    SOURCE_POLE_F0 = 2.2  # a broad pole below this many times F0 may be the voice source (see _pick)
    MIN_HOLD = 2          # frames a shown shape stays (except closing on real silence or a clear closure)
    MARGIN = 0.10         # score margin a new shape needs over the shown one
    SCORE_KEEP = 0.35     # weight of the previous frame's scores in the blend
    CENTRE_PRIOR_FRAMES = 60.0   # the pitch-chosen centre prior counts as this many voiced frames (~2.5 s of voiced speech)
    CLOSURE_DROP_DB = (11.0, 16.0)  # oral-band drop below the recent vowels: no closure .. certain closure (_closure)
    CLOSURE_REF_MS = 160.0        # _closure's reference: the loudest sonorant oral level of this much past audio
    CLOSURE_FRONT_DB = 6.0        # per-Hz level of 1.7-4 kHz over 1-1.7 kHz above which a window is a front vowel
    CLOSE_NOW = 0.8               # closure evidence that closes the mouth at once (see _decide)
    MIN_SPEECH_DB = -50.0         # the speech level never learns from blocks quieter than this (dBFS)

    def __init__(self, sample_rate: int = 24000, fps: int = 25, lead_ms: float = 20.0):
        if sample_rate < 16000:
            raise ValueError("VisemeAnalyzer needs sample_rate >= 16000 (formants up to 6 kHz)")
        if fps <= 0 or sample_rate // fps <= 0:
            raise ValueError("bad fps")
        sr = int(sample_rate)
        self.sample_rate = sr
        self.fps = int(fps)
        self.spf = sr // self.fps
        self.lead = int(round(lead_ms * sr / 1000.0))
        self._blk = sr // 100                         # 10 ms gate block
        self._past_blocks = 5                         # the gate looks 50 ms back ...
        self._nblocks = 7                             # ... and 15 ms ahead: 7 blocks in all
        self._pre = self._past_blocks * self._blk + self._blk // 2  # analysis centre within the segment
        self._seg_len = self._nblocks * self._blk
        self._half_win = self._seg_len - self._pre    # 30 ms window = 3 blocks, centred on the analysis point
        self._win = 2 * self._half_win
        # FFT long enough that the circular autocorrelation is exact up to the longest pitch lag (80 Hz).
        max_lag = int(math.ceil(sr / self.F0_RANGE[0]))
        self._nfft = 1 << int(math.ceil(math.log2(self._win + max_lag)))
        # Keep bins up to 6 kHz; irfft of those gives the autocorrelation at fs_lpc (~12 kHz).
        self._nb = int(round(self._nfft * 6000.0 / sr)) + 1
        self._n12 = 2 * (self._nb - 1)
        self.fs_lpc = self._n12 * sr / self._nfft
        self._hi_bin = int(round(self._nfft * 4000.0 / sr))  # fricative band: >= 4 kHz
        # nasal-murmur bands (_nasality): the low resonance, the /m/ antiresonance region, the F2 region, the F3 region
        self._nasal_bins = [int(round(self._nfft * hz / sr)) for hz in (150.0, 500.0, 600.0, 1300.0, 2500.0, 4500.0)]
        self._lag_lo = int(math.floor(self.fs_lpc / self.F0_RANGE[1]))
        self._lag_hi = int(math.ceil(self.fs_lpc / self.F0_RANGE[0]))
        self._hann = np.hanning(self._win + 2)[1:-1]
        self._hann_pow = float(np.dot(self._hann, self._hann))
        # Normalised autocorrelation of the window itself (Boersma's correction for the window's taper).
        hw = np.fft.rfft(self._hann, self._nfft)
        wr = np.fft.irfft((hw.real ** 2 + hw.imag ** 2)[:self._nb], self._n12)
        self._win_ac = wr[self._lag_lo:self._lag_hi + 1] / wr[0]
        p = self.ORDER
        lags = np.arange(p + 1)
        self._lag_win = np.exp(-0.5 * (2 * math.pi * self.LAG_WINDOW_HZ * lags / self.fs_lpc) ** 2)
        self._lag_win[0] = 1.0001                     # white-noise correction: keeps the Toeplitz system well conditioned
        self._toep = np.abs(lags[:p, None] - lags[None, :p])
        self._companion = np.zeros((p, p))
        self._companion[np.arange(1, p), np.arange(p - 1)] = 1.0
        self._env_freqs = np.arange(257) * (self.fs_lpc / 512.0)
        # Block-level weights of the activity blend, relative to the analysis centre: -20, -10, 0, +10 ms (the
        # a 0.34/0.45/0.21 blend of neighbouring gate samples, leaning forward within the lookahead we
        # have so onsets are not late).
        c = self._past_blocks
        self._gate_idx = np.array([c - 2, c - 1, c, c + 1])
        self._gate_w = np.array([0.1, 0.2, 0.4, 0.3])
        # Closure detector (_closure): 20 ms Hann windows at a 10 ms hop, the last one ending at the segment's end, so
        # they sit at ... -25, -15, -5, +5 ms around the analysis centre. Those up to -15 ms feed the reference, the
        # last three (-15 .. +5 ms, the frame's own span) the evidence. Bands: L 80-400 Hz (nasal murmur, voice bar,
        # F1 of close vowels), 400-1000 / 1000-1700 / 1700-4000 Hz (together the oral band), S 4-8 kHz (hiss).
        cw = sr // 50
        self._cl_win = cw
        self._cl_off = (self._seg_len - cw) % self._blk
        self._cl_n = (self._seg_len - cw) // self._blk + 1
        self._cl_ref_n = self._cl_n - 2
        self._cl_hann = np.hanning(cw + 2)[1:-1]
        self._cl_nfft = 1 << int(math.ceil(math.log2(cw)))
        e = [int(round(hz * self._cl_nfft / sr)) for hz in (80.0, 400.0, 1000.0, 1700.0, 4000.0, 8000.0)]
        self._cl_edges = e
        self._cl_norm = 2.0 / (self._cl_nfft * float(np.dot(self._cl_hann, self._cl_hann)))  # -> mean power per sample
        self._cl_front_norm = 10.0 * math.log10((e[3] - e[2]) / (e[4] - e[3]))  # 1.7-4 kHz vs 1-1.7 kHz, per Hz
        self._cl_ref_len = int(round(self.CLOSURE_REF_MS * sr / 1000.0))
        # slow, per-session adaptation (kept across replies)
        self._floor_db = -75.0        # noise floor (dBFS)
        self._peak_db = -18.0         # speech level (dBFS): typical normalised TTS
        self._recent_max = -120.0     # loudest block since the last peak update (decays)
        self._peak_n = 0.0            # speech-level updates so far (fast adaptation at first)
        self._logf0 = math.log(165.0)
        self._f0_n = 0.0
        self._cen_sum = np.zeros(2)   # decayed sums of (log F1, log F2) over good voiced frames
        self._cen_n = 0.0
        self.reset_reply()

    # -- public API -------------------------------------------------------------------------------------------------
    def lookahead_samples(self) -> int:
        """Samples needed after the end of frame k's slice before frame k can be analysed (360 = 15 ms with the
        defaults). The caller passes at least (k+1)*spf + lookahead_samples() samples unless final=True."""
        return max(0, self.spf // 2 + self.lead + self._half_win - self.spf)

    def reset_reply(self) -> None:
        """A new reply starts: reset the fast state (shown shape, holds, scores, easing, the closure detector's recent
        vowels, the last pitch lag); keep the slow speaker adaptation (noise floor, speech level, pitch, formant
        centre)."""
        self._shape = "X"
        self._held = self.MIN_HOLD
        self._open_run = 0                         # frames the mouth has been open (shape != X) in a row
        self._scores = np.zeros(len(SHAPES))
        self._scores[0] = 1.0
        self._open = 0.0
        self._level = 0.0
        self._cl_hist: deque = deque()            # (window centre in samples, oral dB) of recent sonorant windows
        self._cl_last = -(1 << 62)                 # centre of the newest window already offered to _cl_hist
        self._prev_lag = 0                         # pitch lag of the last frame if it was periodic (see _step)

    @property
    def adaptation(self) -> dict:
        """The slow per-session state, for diagnostics (dBFS, Hz)."""
        c1, c2 = self._centre()
        return {"floor_db": round(self._floor_db, 1), "peak_db": round(self._peak_db, 1),
                "f0": round(math.exp(self._logf0), 1), "centre_f1": round(math.exp(c1)),
                "centre_f2": round(math.exp(c2)), "voiced_frames": round(self._cen_n, 1)}

    def analyze(self, pcm, k: int, final: bool = False) -> VisemeFrame:
        """Mouth shape for frame k. pcm: int16 mono (numpy array or bytes-like) of the reply so far, index 0 = reply
        start. Audio missing beyond the end of pcm is read as silence (zero padding). That is what final=True
        declares (no more audio will come); with final=False the caller must already have supplied the lookahead
        (see lookahead_samples()), so both cases are analysed alike."""
        t0 = time.thread_time()
        if not isinstance(pcm, np.ndarray):
            pcm = np.frombuffer(pcm, dtype=np.int16)
        centre = k * self.spf + self.spf // 2 + self.lead
        start = centre - self._pre
        seg, lo, hi = self._segment(pcm, start)
        frame = self._step(seg, start, lo, hi)
        frame.ms = (time.thread_time() - t0) * 1000.0
        return frame

    # -- internals --------------------------------------------------------------------------------------------------
    def _segment(self, pcm: np.ndarray, start: int) -> tuple[np.ndarray, int, int]:
        """pcm[start:start+seg_len] as float64, zero-padded outside the available audio, and the range [lo, hi) of
        the segment that holds real audio (the rest is padding: before the reply's start or past its end)."""
        end = start + self._seg_len
        n = len(pcm)
        if start >= 0 and end <= n:
            return pcm[start:end].astype(np.float64), 0, self._seg_len
        out = np.zeros(self._seg_len)
        lo, hi = max(start, 0), min(end, n)
        if hi <= lo:
            return out, 0, 0
        out[lo - start:hi - start] = pcm[lo:hi]
        return out, lo - start, hi - start

    def _centre(self) -> tuple[float, float]:
        """Speaker centre (log F1, log F2): a prior chosen by pitch, pulled towards the observed mean as voiced frames
        accumulate (the prior counts as CENTRE_PRIOR_FRAMES frames, so one short reply cannot drag it far)."""
        t = (self._logf0 - math.log(_PRIOR_F0[0])) / (math.log(_PRIOR_F0[1]) - math.log(_PRIOR_F0[0]))
        t = min(1.0, max(0.0, t))
        p1 = math.log(_PRIOR_F1[0]) + t * (math.log(_PRIOR_F1[1]) - math.log(_PRIOR_F1[0]))
        p2 = math.log(_PRIOR_F2[0]) + t * (math.log(_PRIOR_F2[1]) - math.log(_PRIOR_F2[0]))
        n0 = self.CENTRE_PRIOR_FRAMES
        d = n0 + self._cen_n
        return (n0 * p1 + self._cen_sum[0]) / d, (n0 * p2 + self._cen_sum[1]) / d

    def _gate(self, seg: np.ndarray, lo: int, hi: int) -> tuple[float, bool, float]:
        """Per-10 ms activity: returns (activity 0..1 at the analysis centre, real silence, loudest real block dBFS
        among the last three). lo, hi: the real-audio range of seg. Blocks reaching into the zero padding (before
        the reply's start, past its end) count as silence but never adapt the noise floor: a reply whose length is
        not a multiple of the frame would otherwise reset the floor at its last frame."""
        blocks = seg[:self._nblocks * self._blk].reshape(self._nblocks, self._blk)
        lv = 10.0 * np.log10(blocks.var(axis=1) + 1e-3) - 90.309  # dBFS of each block (DC removed)
        thr = max(self._floor_db + 9.0, self._peak_db - 38.0, -66.0)
        g = np.clip((lv - thr) * 0.125, 0.0, 1.0)                 # soft: fully active 8 dB above the threshold
        activity = float(np.dot(self._gate_w, g[self._gate_idx]))
        silent = not bool((lv > thr).any())
        b0, b1 = -(-lo // self._blk), hi // self._blk              # blocks lying entirely inside the real audio
        c = self._past_blocks
        if b0 <= c < b1:
            # Noise floor, from the block at the analysis centre: follows quiet blocks down quickly and creeps up
            # slowly (so steady line noise raises it), never above 35 dB under the speech level (long speech without
            # pauses cannot push the threshold into the speech).
            now = float(lv[c])
            if now < self._floor_db:
                self._floor_db = max(-95.0, self._floor_db + 0.5 * (now - self._floor_db))
            else:
                self._floor_db = min(self._floor_db + 0.004 * min(now - self._floor_db, 20.0), self._peak_db - 35.0)
        real = lv[max(c - 1, b0):b1]
        return activity, silent, float(real.max()) if real.size else -120.0

    def _track_peak(self, loudest: float) -> None:
        """Speech level. Called only for unmistakably voiced frames (see _step) and never from blocks below
        MIN_SPEECH_DB, so steady noise, hum or hiss -- even in a fresh session -- is not taken for speech. Jumps up
        to louder speech and relaxes towards the recent loud blocks -- quickly while the session is new (a running
        mean over the first ~2 s of voiced speech, so a quiet voice is not "too quiet" for its whole first reply),
        then with a time constant of a few seconds of speech. Pauses do not pull it down."""
        if loudest < self.MIN_SPEECH_DB:
            return
        if loudest > self._peak_db:
            self._peak_db += 0.5 * (loudest - self._peak_db)
        self._recent_max = max(self._recent_max - 0.4, loudest)
        self._peak_n = min(self._peak_n + 1.0, 50.0)
        self._peak_db += (self._recent_max - self._peak_db) / (self._peak_n + 1.0)

    def _closure(self, seg: np.ndarray, start: int) -> float:
        """0..1 evidence that the mouth is closed for a consonant within this frame's span while the sound goes on
        or stops briefly: the nasal murmur of m/n (only a low resonance leaves the closed mouth), the voice bar of
        b/d/g, the near silence of p/t/k. All of them empty the oral band (400-4000 Hz: F1 of open vowels, F2, F3)
        that every vowel fills, so the cue is a DROP of that band against the speaker's own recent vowels, not a
        fixed spectral ratio (a voice's murmur can be as loud as its vowels, and dark voices have little oral energy
        to begin with). start: the segment's first sample in reply time.

        - Per 20 ms window (see __init__): the band levels.
        - Reference: the highest oral level among the sonorant windows (low band present, not hiss-dominated) of the
          last CLOSURE_REF_MS, so it follows the speaker's syllables, not a stressed vowel a second ago, and is gone
          after a pause (an utterance-initial nasal has no vowel to compare with and is not detected).
        - Evidence: the largest drop below the reference among the windows of the frame's own span, held in two
          neighbouring windows (~30 ms: closures last longer, while a single quiet window can be a gap between the
          sparse pulses of creaky voice), ramped over CLOSURE_DROP_DB. Windows with strong hiss (s, sh: they empty
          the oral band too but show the teeth) and windows with a front-vowel spectrum do not count: i and the
          y-glides have F2/F3 20-30 dB under a low F1, but keep a peak above 1.7 kHz over a valley at 1-1.7 kHz,
          while a closed mouth's spectrum only falls with frequency.

        Measured on local TTS voices (tools/eval_visemes.py): closures drop the oral band 15-35 dB; back rounded vowels
        and most w keep F2 inside 400-1000 Hz and drop it 8-14 dB."""
        w = np.lib.stride_tricks.sliding_window_view(seg[self._cl_off:], self._cl_win)[::self._blk]
        w = (w - w.mean(axis=1, keepdims=True)) * self._cl_hann
        sp = np.fft.rfft(w, self._cl_nfft, axis=1)
        p = np.add.reduceat(sp.real ** 2 + sp.imag ** 2, self._cl_edges, axis=1)[:, :5] * self._cl_norm
        db = 10.0 * np.log10(p + 1e-3) - 90.309       # L, 400-1000, 1000-1700, 1700-4000, S (dBFS)
        low, hiss = db[:, 0], db[:, 4]
        oral = 10.0 * np.log10(p[:, 1:4].sum(axis=1) + 1e-3) - 90.309
        front = db[:, 3] + self._cl_front_norm - db[:, 2] > self.CLOSURE_FRONT_DB
        # offer the reference windows not seen by an earlier frame to the history, then forget what is too old
        n_ref = self._cl_ref_n
        centres = start + self._cl_off + self._cl_win // 2 + self._blk * np.arange(n_ref)
        sonorant = (low[:n_ref] > oral[:n_ref] - 15.0) & (hiss[:n_ref] < oral[:n_ref] + 3.0)
        hist = self._cl_hist
        for t, ok, level in zip(centres.tolist(), sonorant.tolist(), oral[:n_ref].tolist()):
            if t > self._cl_last:
                self._cl_last = t
                if ok:
                    hist.append((t, level))
        horizon = int(centres[-1]) - self._cl_ref_len
        while hist and hist[0][0] < horizon:
            hist.popleft()
        if not hist:
            return 0.0
        ref = max(level for _, level in hist)
        span = slice(n_ref - 1, None)
        drop = np.where((hiss[span] > ref - 20.0) | front[span], 0.0, ref - oral[span])
        drop = np.minimum(drop[:-1], drop[1:])
        a, b = self.CLOSURE_DROP_DB
        return min(1.0, max(0.0, (float(drop.max()) - a) / (b - a)))

    def _formants(self, r12: np.ndarray, f0: float) -> tuple[float, float]:
        """LPC on the 12 kHz autocorrelation: (F1, F2) in Hz, 0 when not found. f0: the voice's pitch (Hz)."""
        p, mu = self.ORDER, self.PREEMPH
        r = r12[:p + 2]
        # pre-emphasis y[n] = x[n] - mu x[n-1] applied to the autocorrelation: r_y[k] = (1+mu²) r[k] - mu (r[k-1]+r[k+1])
        rp = (1.0 + mu * mu) * r[:p + 1] - mu * (np.concatenate(([r[1]], r[:p])) + r[1:p + 2])
        rp = rp * self._lag_win
        try:
            a = np.linalg.solve(rp[self._toep], -rp[1:p + 1])
        except np.linalg.LinAlgError:
            return 0.0, 0.0
        comp = self._companion
        comp[0, :] = -a
        z = np.linalg.eigvals(comp)
        z = z[(z.imag > 0.0) & (np.abs(z) > 1e-6)]  # one root per conjugate pair
        f = np.angle(z) * (self.fs_lpc / (2 * math.pi))
        bw = -np.log(np.abs(z)) * (self.fs_lpc / math.pi)
        keep = (f > 150.0) & (f < 5200.0) & (bw < np.where(f < 1500.0, 900.0, 600.0))
        f, bw = f[keep], bw[keep]
        order = np.argsort(f)
        f1, f2 = self._pick(f[order].tolist(), bw[order].tolist(), f0)
        if not f2:
            f1, f2 = self._envelope_peaks(a)
        return f1, f2

    def _pick(self, freqs: list[float], bws: list[float], f0: float) -> tuple[float, float]:
        """F1 = the first plausible pole in 200..F1_MAX Hz, F2 = the next pole at least 150 Hz higher, below 3400 Hz.
        A broad pole around the first harmonics is skipped when a narrower one follows below F1_MAX: it is the voice
        source (a strong fundamental, common in high and breathy voices), not the first resonance."""
        f1_max = self.F1_MAX
        src = max(250.0, self.SOURCE_POLE_F0 * f0)
        f1 = 0.0
        i = 0
        while i < len(freqs):
            fr = freqs[i]
            if fr > f1_max:
                return 0.0, 0.0
            if fr >= 200.0:
                if (fr < src and bws[i] > 250.0 and i + 1 < len(freqs) and freqs[i + 1] <= f1_max
                        and bws[i + 1] < bws[i]):
                    i += 1
                    continue
                f1 = fr
                break
            i += 1
        if not f1:
            return 0.0, 0.0
        for fr in freqs[i + 1:]:
            if fr >= f1 + 150.0:
                return f1, (fr if fr <= 3400.0 else 0.0)
        return f1, 0.0

    def _envelope_peaks(self, a: np.ndarray) -> tuple[float, float]:
        """Fallback: the first two peaks of the LPC envelope 1/|A(f)|² (used when pole picking finds no F2)."""
        spec = np.fft.rfft(np.concatenate(([1.0], a)), 512)
        mag = spec.real ** 2 + spec.imag ** 2                 # |A|²: envelope peaks are its minima
        m = mag[1:-1]
        idx = np.nonzero((m < mag[:-2]) & (m <= mag[2:]))[0] + 1
        peaks = [float(self._env_freqs[i]) for i in idx]
        f1 = next((fr for fr in peaks if 200.0 <= fr <= self.F1_MAX), 0.0)
        if not f1:
            return 0.0, 0.0
        f2 = next((fr for fr in peaks if f1 + 150.0 <= fr <= 3400.0), 0.0)
        return f1, f2

    def _step(self, seg: np.ndarray, start: int, lo: int, hi: int) -> VisemeFrame:
        """Features of one analysis segment -> raw class scores (each branch sums to 1) -> _decide."""
        activity, silent, loudest = self._gate(seg, lo, hi)
        closure = self._closure(seg, start)

        w = seg[-self._win:]
        w = (w - w.mean()) * self._hann
        energy = float(np.dot(w, w))
        win_db = 10.0 * math.log10(energy / self._hann_pow + 1e-3) - 90.309
        # loudness relative to the speaker's speech level: 1 at the level of stressed vowels, 0 at 30 dB below
        loud = min(1.0, max(0.0, (win_db - self._peak_db + 30.0) / 24.0))

        voiced, f1, f2 = False, 0.0, 0.0
        raw = np.zeros(len(SHAPES))
        jaw = 0.0
        if silent or activity <= 0.0 or energy <= 0.0:
            raw[0] = 1.0
            self._prev_lag = 0
        else:
            spec = np.fft.rfft(w, self._nfft)
            pw = spec.real ** 2 + spec.imag ** 2
            total = float(pw[1:].sum()) + 1e-12
            hf = float(pw[self._hi_bin:].sum()) / total
            r12 = np.fft.irfft(pw[:self._nb], self._n12)
            rn = r12[self._lag_lo:self._lag_hi + 1] / (r12[0] * self._win_ac + 1e-12)
            li = int(np.argmax(rn))
            # periodic: an autocorrelation peak at a pitch lag, in a frame not dominated by hiss. Low-pass noise and
            # mains hum decay from the shortest lag, so a maximum there is no pitch; one at the longest lag is a voice
            # at or below 80 Hz (creak, very low voices) and counts.
            vpk = float(rn[li]) if li > 0 and hf < 0.35 else 0.0
            # The slow speaker adaptation (speech level, pitch) learns only from unmistakable voice: periodic with
            # the same period (+-12 %) as the frame before. A random autocorrelation peak of noise does not repeat
            # (measured: 0 of 1500 frames of pink noise, 1 of 1500 of brown noise; 61 % of periodic speech frames).
            lag, prev = li + self._lag_lo, self._prev_lag
            self._prev_lag = lag if vpk > 0.45 else 0
            clear = vpk > 0.6 and prev > 0 and abs(lag - prev) <= 0.12 * lag
            if clear:
                self._track_peak(loudest)
            voiced = vpk > 0.45 and loud > 0.15  # periodic, not hiss-dominated, not faint
            f0 = math.exp(self._logf0)
            if voiced:
                # octave check: prefer half the lag when it is almost as periodic (avoids halving F0)
                half = lag // 2 - self._lag_lo
                if half >= 0 and rn[half] > 0.85 * vpk:
                    li = half
                f0 = self.fs_lpc / (li + self._lag_lo)
                self._update_f0(f0, vpk, loud)
            # Formants also for loud, low-band but aperiodic frames: breathy vowel tails, whispery, rough or creaky
            # voice and /h/ still have the vowel's resonances, and the mouth should follow them.
            sonorant = voiced or (hf < 0.2 and loud > 0.3)
            if sonorant:
                f1, f2 = self._formants(r12, f0)
            # A clear nasal murmur by its absolute spectral shape (see _nasality) also pushes towards X, with the
            # authority it always had: it scales the vowel scores down but, unlike the relative closure test, does
            # not close the mouth at once (its fixed ratios also fire on some back /u/).
            nasal = self._nasality(pw) if voiced else 0.0
            presence = activity * min(1.0, loud * 1.6)
            if sonorant and f1 and f2:
                post, jaw = self._vowel_scores(f1, f2, vpk, loud, learn=max(closure, nasal) < 0.3)
                weight = presence if voiced else 0.7 * presence
                raw[1:] = weight * post
                raw[0] = 1.0 - weight
            elif hf > 0.3 and not voiced:
                # unvoiced hiss (s, sh, f, ts ...): teeth close together, lips spread -> narrow I, a little E. From a
                # closed mouth it must be strong to open it: a stop burst (k, t, p after silence or a closure) is
                # hiss for a moment too, and should not flash an I before its vowel.
                hiss = presence * (0.85 if self._shape != "X" else 0.55)
                raw[2], raw[4] = 0.7 * hiss, 0.3 * hiss
                raw[0] = 1.0 - hiss
                jaw = 0.15
            else:
                # no usable formants (weak or noisy frames, bursts): keep the current look, weakly
                raw[0] = 1.0 - 0.6 * presence
                cur = SHAPES.index(self._shape)
                raw[cur if cur else 4] += 0.6 * presence
                jaw = 0.3
            shut = max(closure, nasal)
            if shut > 0.0:
                # lips or tongue closed while the sound goes on (m, n, b, p ...): towards X, which wins outright once
                # the evidence is complete
                raw[1:] *= 1.0 - shut
                raw[0] = 1.0 - float(raw[1:].sum())
                jaw *= 1.0 - shut
        return self._decide(raw, silent, closure, jaw * (0.35 + 0.65 * loud), loud, voiced, f1, f2)

    def _nasality(self, pw: np.ndarray) -> float:
        """0..1: how much a voiced frame looks like a nasal murmur by its absolute spectral shape (mouth closed, sound
        through the nose): a strong resonance below 500 Hz and almost nothing above it -- the /m/ antiresonance empties
        600-1300 Hz and the closed mouth leaves no F2/F3 energy. Low-F1 vowels differ: /u/ keeps its F2 inside
        600-1300 Hz and /i/ has strong F2/F3 above 2.5 kHz. Fixed thresholds (dB): it misses many murmurs in running
        speech and fires on some very back /u/, so it is only a weak cue next to _closure's relative test; it helps
        where that test has no good reference: a nasal right after a front vowel (i, ü) or with no vowel before it."""
        b = self._nasal_bins
        low = float(pw[b[0]:b[1]].sum()) + 1e-9
        mid = float(pw[b[2]:b[3]].sum()) + 1e-9
        f2r = float(pw[b[3]:b[4]].sum()) + 1e-9
        f3r = float(pw[b[4]:b[5]].sum()) + 1e-9
        s1 = (10.0 * math.log10(low / mid) - 24.0) / 6.0
        s2 = (10.0 * math.log10(low / f2r) - 28.0) / 6.0
        s3 = (10.0 * math.log10(low / f3r) - 33.0) / 6.0
        return min(1.0, max(0.0, s1)) * min(1.0, max(0.0, s2)) * min(1.0, max(0.0, s3))

    def _update_f0(self, f0: float, vpk: float, loud: float) -> None:
        """Slow mean of log F0 over clearly voiced frames (selects the speaker-centre prior); outliers ignored."""
        if vpk < 0.6 or loud < 0.5:
            return
        lf = math.log(f0)
        if self._f0_n > 20 and abs(lf - self._logf0) > 0.7:
            return
        self._f0_n = min(self._f0_n + 1.0, 200.0)
        self._logf0 += (lf - self._logf0) / max(self._f0_n, 10.0)

    def _vowel_scores(self, f1: float, f2: float, vpk: float, loud: float, learn: bool) -> tuple[np.ndarray, float]:
        """Posterior over A I U E O (Gaussian classes in the speaker-normalised space) and the jaw opening from F1.

        A frame far from every class (a mis-picked formant, a breathy vowel offset) is not trusted: its posterior is
        blended with the vowel scores already shown, so it cannot flash a wrong shape."""
        c1, c2 = self._centre()
        n = np.array([math.log(f1) - c1, math.log(f2) - c2])
        maha = (((n - _MEAN) / _SD) ** 2).sum(axis=1)
        d2 = maha + _LOGDET
        post = np.exp(-0.5 * (d2 - d2.min()))
        post /= post.sum()
        nearest = float(maha.min())
        if nearest > 6.0:  # outside every class's ~95 % region
            conf = math.exp(-(nearest - 6.0) / 4.0)
            prev = self._scores[1:]
            ps = float(prev.sum())
            post = conf * post + (1.0 - conf) * (prev / ps if ps > 0.05 else np.full(len(VOWELS), 0.2))
        if learn and vpk > 0.6 and loud > 0.4 and nearest < 9.0:
            # learn the speaker centre from clear voiced frames, winsorised so a mis-picked formant cannot drag it
            self._cen_sum += np.clip(n, -0.6, 0.6) + (c1, c2)
            self._cen_n += 1.0
            if self._cen_n > 1500.0:  # forget slowly (about a minute of voiced speech)
                self._cen_sum *= 1500.0 / self._cen_n
                self._cen_n = 1500.0
        jaw = min(1.0, max(0.12, 0.45 + 0.8 * float(n[0])))
        # intensity scales the shape: a quiet/low-jaw A reads as E, a quiet O as U
        t = min(1.0, max(0.0, (0.42 - jaw * (0.35 + 0.65 * loud)) / 0.2))
        if t > 0.0:
            post[3] += t * post[0]
            post[0] *= 1.0 - t
            post[2] += t * post[4]
            post[4] *= 1.0 - t
        return post, jaw

    def _decide(self, raw: np.ndarray, silent: bool, closure: float, open_target: float, loud: float,
                voiced: bool, f1: float, f2: float) -> VisemeFrame:
        """Score blending, hysteresis and minimum hold; eased openness and level."""
        if silent:
            self._scores = raw
        else:
            # Onset from a closed mouth, or a closure: barely blend, so the mouth opens on the first frame with sound
            # and closes on the first frame of a closure (the blend is there to steady the vowel classes; the hold
            # and margin below already prevent flicker).
            onset = self._shape == "X" and raw[0] < 0.5
            keep = 0.1 if onset or closure >= 0.5 else self.SCORE_KEEP
            self._scores = keep * self._scores + (1.0 - keep) * raw
        sc = self._scores
        cand = SHAPES[int(np.argmax(sc))]
        cur = self._shape
        # Real silence closes the mouth at once; so does a clear closure, but only once the mouth has been open for
        # MIN_HOLD frames: the mouth then never opens or closes for a single frame, and only the open shape just
        # before a closure may show for one frame (DESIGN: "a shape holds >= 2 frames unless the mouth closes").
        # Without this a closure right after a vowel change (a diphthong, or an m read as U before its vowel) waited
        # for the hold and was lost.
        closing = closure >= self.CLOSE_NOW and cand == "X" and self._open_run >= self.MIN_HOLD
        if silent or closing:
            if cur != "X":
                self._shape, self._held = "X", 1
            else:
                self._held += 1
        elif cand != cur and self._held >= self.MIN_HOLD and sc[SHAPES.index(cand)] > sc[SHAPES.index(cur)] + self.MARGIN:
            self._shape, self._held = cand, 1
        else:
            self._held += 1
        self._open_run = 0 if self._shape == "X" else self._open_run + 1
        if self._shape == "X":
            self._open = 0.0  # the mouth closes with the shape, at once
        else:
            target = max(0.1, open_target)
            self._open += (0.7 if target > self._open else 0.45) * (target - self._open)
        # the level drives head motion: it follows the loudness while there is voice or an open mouth, so steady
        # noise (which keeps the mouth closed) does not move the head
        level = 0.0 if silent or (self._shape == "X" and not voiced) else loud
        self._level += (0.6 if level > self._level else 0.2) * (level - self._level)
        return VisemeFrame(shape=self._shape, openness=round(self._open, 4), level=round(self._level, 4),
                           voiced=voiced, f1=round(f1, 1) if voiced else 0.0, f2=round(f2, 1) if voiced else 0.0,
                           scores={s: float(v) for s, v in zip(SHAPES, sc)})
