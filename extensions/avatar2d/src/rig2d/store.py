"""The pack library in the extension's data directory: imports, versions, the current pack.

    from rig2d.store import PackStore, Limits, ImportProblem, StoreError
    s = PackStore(data_dir)
    r = s.import_zip(zip_bytes, name="my-avatar.zip")      # stage + validate + commit in one call
    s.set_active(r["pack"])                                # persisted in state.json
    pack_id, version, pack_dir, variant = s.active()

Layout under DATA (nothing here is ever a symlink; every write is a temp file or temp directory renamed into place):

    state.json            {"format": 1, "active": {"pack", "version", "variant"} | null,
                           "packs": {id: {"next": n, "variant": vid | null}}, ...other modules' keys kept as they are}
    packs/<id>/<n>/       an imported pack version, immutable: pack.json, the PNGs it references, SHA256SUMS
                          (regenerated, so load_pack verifies the copy) and meta.json (summary, warnings, source)
    imports/<import>/     staging: meta.json, parts/ or upload.zip while uploading, tree/ while checking (removed
                          right after), pack/ (the checked candidate) and report.json until commit or discard; staging
                          older than 24 h is removed by cleanup()

Imports. An upload is a zip with either a ready pack (pack.json at the zip root or inside exactly one top-level folder)
or parts (rects.json at the root or one folder down, base.png next to it, the sprites next to it or in sprites/). The
zip is checked before anything is extracted: the central directory itself is bounded (its size and the number of
records zipfile would parse), then the entry names, symlinks and special files, encryption, duplicates and the declared
sizes. It is extracted with the actual sizes counted. Before any image is decoded, every extracted file that starts
with the PNG signature (whatever its name: decode_png reads anything with the signature) has its IHDR checked
(side <= 4096) and the decoding memory of the whole upload is estimated from the IHDRs (sizes and bit depths) and kept
within Limits.memory. Then the pack is validated by rig2d.pack.load_pack (ready packs) or built by
rig2d.importer.build (parts; the short rects form {"eyes": [x, y, w, h], ...} is converted first, and every file name
in rects.json must stay inside the upload). File names in pack.json / rects.json must match the upload exactly
(not only up to case), so an upload behaves the same on case-sensitive and case-insensitive file systems.
Problems come back as plain-language dicts from rig2d.messages; errors block the import, warnings do not.

Ids. A ready pack and a rects.json with "id" bring their own id. Otherwise the id comes from the upload's file name,
the same name always giving the same id: "My Avatar.zip" -> "My-Avatar"; a name with other characters (a Chinese
name, say) keeps its ASCII part (or "avatar") and gets a short hash of the whole name ("avatar-<8 hex>"), so different
names never share a pack.
Without any name the id is random. The summary's "id_from" says which ("pack", "rects", "name", "generated").

Versions. Importing an id that exists adds the next version number (numbers are never reused, not even after the
whole pack was deleted); the newest 3 versions of a pack are kept, never deleting the active one. A commit activates
the new version only when asked to or when the library had nothing to show. The library may hold at most 1 GiB (a
warning from 800 MiB): the extension's upgrade snapshot cannot restore more.

The module itself only needs the standard library; rig2d.pack / rig2d.importer / rig2d.animator (numpy, OpenCV) are
imported when a pack is validated or built. Methods are thread-safe; mutations also take an flock on DATA/.lock.
Validation runs in the calling thread and decodes every image of the upload (estimated to need at most
Limits.memory), so callers on an event loop should run import_finish / import_zip / check_local / ensure_placeholder
in a worker thread.
"""
from __future__ import annotations

import contextlib
import hashlib
import json
import logging
import os
import re
import secrets
import shutil
import stat
import struct
import threading
import time
import unicodedata
import zipfile
import zlib
from dataclasses import dataclass
from typing import Any, BinaryIO, Iterable, Iterator

from . import messages
from .messages import problem, size_text

try:
    import fcntl
except ImportError:  # pragma: no cover - not on the supported platforms (macOS, Linux)
    fcntl = None  # type: ignore[assignment]

log = logging.getLogger("rig2d.store")

MiB = 1024 * 1024
GiB = 1024 * MiB

ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")   # = rig2d.pack.ID_RE (copied: stdlib-only import)
IMPORT_RE = re.compile(r"^[0-9a-f]{16}$")
VERSION_RE = re.compile(r"^[1-9][0-9]{0,8}$")
PART_RE = re.compile(r"^([0-9]{5})\.part$")
STATE_FORMAT = 1
LOCAL_VERSION = 0                    # the version number of the pack_path pack (it is not stored in the library)
PLACEHOLDER_ID = "placeholder"
PLACEHOLDER_LABEL = "几何占位角色"
CONTRACT_EXPRESSIONS = ("smile", "surprised", "thinking", "blink", "nod", "tilt", "eyes_wide")  # = rig2d.animator
SKIP_NAMES = frozenset({".DS_Store", "Thumbs.db", "desktop.ini"})
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"
COPY_CHUNK = MiB
TEMP_AGE_S = 600.0                   # leftovers of interrupted writes older than this are removed by cleanup()
MAX_PROBLEMS = 50                    # problems listed per check (the UI shows the first few)
MAX_TEXT_BYTES = MiB                 # rects.json, pack.json and SHA256SUMS: a few KB normally; parsed whole into memory
NORMALIZED_RECTS = "rects.normalized.json"   # written next to rects.json (the importer resolves paths from there)
EYE_BOUNDS_MIN_PX = 6                # eye-state content edges further apart than this (and 4% of the rect) warn
EYE_BOUNDS_FRAC = 0.04
CD_RECORD = 46                       # fixed part of a zip central-directory record (then name, extra, comment)

# Decoding memory model (bytes per pixel), measured with rig2d.pack.decode_png and rig2d.importer.build on CPython
# 3.11 / numpy / OpenCV (see tests/test_store.py test_memory_estimate): every decoded image is kept as RGBA uint8 while
# a pack is checked or built; decoding one image needs extra room on top of that, much more for 16-bit PNGs (they go
# through a uint32 array: a single 4096 x 4096 16-bit PNG peaks at ~900 MB); and the importer's output pack is loaded
# twice (validation, then the result) on top of its cached sources.
DECODED_BPP = 4
DECODE_EXTRA_BPP_8 = 4
DECODE_EXTRA_BPP_16 = 52
OUTPUT_BPP = 8
DECODE_OVERHEAD = 32 * MiB           # buffers of a build that do not scale with the pixels (PNG encoding, the zip)


@dataclass(frozen=True)
class Limits:
    """Import and library limits."""
    upload: int = 200 * MiB          # the zip as uploaded
    unpacked: int = 300 * MiB        # sum of the extracted files
    files: int = 2000                # extracted files (junk such as __MACOSX/ is not counted)
    entries: int = 8000              # raw zip entries, including folders and skipped junk
    zip_index: int = 8 * MiB         # the zip's central directory (8000 entries need well under 4 MiB)
    side: int = 4096                 # largest PNG side accepted (checked from the IHDR before decoding)
    work_side: int = 2048            # larger packs are drawn from a scaled working copy (rig2d.scale)
    memory: int = 512 * MiB          # estimated peak memory of checking/building one upload (the engine has 1 GB
                                     # in all, live calls included)
    total: int = 1 * GiB             # the whole library (packs/)
    warn_total: int = 800 * MiB      # warn from here
    keep: int = 3                    # versions kept per pack (the active one is always kept as well)
    part_size: int = 8 * MiB         # largest part of a chunked upload
    parts: int = 1000                # part numbers 0 .. parts-1 (the total is bounded by `upload`)
    imports: int = 4                 # staged imports at the same time
    staging_ttl_s: float = 24 * 3600.0


class StoreError(Exception):
    """A refusal by the store. `problems` is a list of plain problems (rig2d.messages); `status` is the HTTP status the
    management API should answer with (400 bad request, 404 unknown, 409 conflict, 413 too large, 422 invalid)."""

    def __init__(self, problems: list[dict] | dict, status: int = 422):
        self.problems = [problems] if isinstance(problems, dict) else list(problems)
        self.status = status
        super().__init__(self.problems[0]["message"] if self.problems else "store error")

    @property
    def code(self) -> str:
        return self.problems[0]["code"] if self.problems else "unknown"


class ImportProblem(StoreError):
    """A refusal while staging or committing an import (too large, not ready, library full, ...)."""


class _Refuse(Exception):
    """Internal: stops an import check with these error problems."""

    def __init__(self, problems: list[dict] | dict):
        self.problems = [problems] if isinstance(problems, dict) else list(problems)
        super().__init__(self.problems[0]["code"] if self.problems else "refused")


# --------------------------------------------------------------------------------------------------------- helpers

def _now_iso(t: float) -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t))


def _fsync_dir(path: str) -> None:
    try:
        fd = os.open(path, os.O_RDONLY)
    except OSError:
        return
    try:
        os.fsync(fd)
    except OSError:
        pass
    finally:
        os.close(fd)


def _atomic_write(path: str, data: bytes, mode: int = 0o600) -> None:
    """Writes `path` as a whole: a temp file in the same directory, fsync, rename over the old one."""
    directory = os.path.dirname(path)
    tmp = os.path.join(directory, f".{os.path.basename(path)}.tmp-{secrets.token_hex(4)}")
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0), mode)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(data)
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp, path)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(tmp)
        raise
    _fsync_dir(directory)


def _write_json(path: str, doc: Any) -> None:
    _atomic_write(path, (json.dumps(doc, ensure_ascii=False, indent=2) + "\n").encode("utf-8"))


def _read_json(path: str) -> Any:
    """The JSON document at `path`, or None when it is missing or unreadable."""
    try:
        with open(path, "rb") as fh:
            return json.loads(fh.read().decode("utf-8"))
    except (OSError, ValueError):
        return None


def _is_real_dir(path: str) -> bool:
    """A directory that is not a symlink."""
    try:
        return stat.S_ISDIR(os.lstat(path).st_mode)
    except OSError:
        return False


def _dir_bytes(path: str) -> int:
    """Sum of the regular files under `path` (symlinks are not followed or counted)."""
    total = 0
    for root, dirs, files in os.walk(path):
        dirs[:] = [d for d in dirs if not os.path.islink(os.path.join(root, d))]
        for name in files:
            try:
                st = os.lstat(os.path.join(root, name))
            except OSError:
                continue
            if stat.S_ISREG(st.st_mode):
                total += st.st_size
    return total


def _png_info(path: str) -> tuple[int, int, int] | None:
    """(width, height, bit depth) from the IHDR of a file that starts with the PNG signature, read without decoding;
    None for anything else. The name does not matter: rig2d.pack.decode_png decodes any file with the signature. A
    file with the signature but no IHDR first is undecodable (libpng requires IHDR first) and also gives None.
    Only regular files are opened (never a FIFO or device, which could block)."""
    try:
        if not stat.S_ISREG(os.lstat(path).st_mode):
            return None
        fd = os.open(path, os.O_RDONLY | getattr(os, "O_NONBLOCK", 0) | getattr(os, "O_NOFOLLOW", 0))
        with os.fdopen(fd, "rb") as fh:
            head = fh.read(26)
    except OSError:
        return None
    if len(head) < 25 or not head.startswith(PNG_SIGNATURE) or head[12:16] != b"IHDR":
        return None
    w, h = struct.unpack(">II", head[16:24])
    return w, h, head[24]


def _end_record(fh: BinaryIO) -> list | None:
    """The end-of-central-directory record exactly as zipfile will read it (ZIP64 aware): zipfile's own finder when
    the running Python has it (so both agree on where the central directory is), else an equivalent search."""
    finder = getattr(zipfile, "_EndRecData", None)
    if finder is not None:
        return finder(fh)
    fh.seek(0, os.SEEK_END)   # a Python whose zipfile lacks _EndRecData (tested by removing it)
    size = fh.tell()
    tail_len = min(size, 22 + 65535)
    fh.seek(size - tail_len)
    tail = fh.read(tail_len)
    pos = tail.rfind(b"PK\x05\x06")
    if pos < 0 or pos + 22 > len(tail):
        return None
    rec = list(struct.unpack("<4s4H2LH", tail[pos:pos + 22]))
    rec += [b"", size - tail_len + pos]
    if pos >= 20 and tail[pos - 20:pos - 16] == b"PK\x06\x07":
        z64 = struct.unpack("<Q", tail[pos - 12:pos - 4])[0]   # relative to the zip's start
        fh.seek(z64)
        r64 = fh.read(56)
        if r64[:4] != b"PK\x06\x06":     # data prepended to the zip: the record sits right before its locator
            z64 = rec[9] - 20 - 56
            fh.seek(max(0, z64))
            r64 = fh.read(56)
        if z64 < 0 or r64[:4] != b"PK\x06\x06":
            return None
        rec[0] = r64[:4]
        rec[4], rec[5], rec[6] = struct.unpack("<3Q", r64[32:56])
        rec[9] = z64
    return rec


def _zip_index(fh: BinaryIO, lim: Limits) -> int:
    """Bounds a zip's central directory before zipfile parses it; returns the number of records in it. zipfile reads
    the directory's declared size into memory and builds one ZipInfo per record it finds there, whatever count the
    end record declares (that count is the uploader's to choose), so the size is capped and the records are walked
    and counted here the way zipfile walks them. Raises _Refuse: not_zip, zip_index_too_big, too_many_files (the
    declared count) or too_many_entries (the records)."""
    try:
        rec = _end_record(fh)
    except (OSError, zipfile.BadZipFile, struct.error, ValueError):
        rec = None
    if not rec:
        raise _Refuse(problem("not_zip"))
    declared, size_cd, offset_cd, location = rec[4], rec[5], rec[6], rec[9]
    if declared > lim.entries:   # an honest count: say how many
        raise _Refuse(problem("too_many_files", got=declared, limit=lim.files))
    start = location - size_cd   # = offset_cd + concat, as zipfile computes it (data may be prepended to a zip)
    if start < 0 or size_cd < 0 or offset_cd < 0:
        raise _Refuse(problem("not_zip"))
    if size_cd > lim.zip_index:
        raise _Refuse(problem("zip_index_too_big", got=size_text(size_cd), limit=size_text(lim.zip_index)))
    fh.seek(start)
    data = fh.read(size_cd)
    pos = records = 0
    while pos < size_cd:
        if pos + CD_RECORD > len(data) or data[pos:pos + 4] != b"PK\x01\x02":
            raise _Refuse(problem("not_zip"))
        n_len, x_len, c_len = struct.unpack("<HHH", data[pos + 28:pos + 34])
        pos += CD_RECORD + n_len + x_len + c_len
        records += 1
        if records > lim.entries:
            raise _Refuse(problem("too_many_entries", got=lim.entries, limit=lim.files))   # stopped counting
    return records


def _display_name(name: str) -> str:
    """A zip entry name safe to show: control characters replaced, length bounded."""
    text = "".join(c if c.isprintable() else "?" for c in name)
    return text if len(text) <= 120 else text[:117] + "..."


def _member(info: zipfile.ZipInfo) -> tuple[list[str] | None, str | None]:
    """(path segments, None) for a safe entry, or (None, problem code) for one that must refuse the whole zip."""
    name = info.filename
    if not name or len(name) > 1024 or any(ord(c) < 32 for c in name) or "\\" in name:
        return None, "unsafe_path"
    if name.startswith("/") or re.match(r"^[A-Za-z]:", name):
        return None, "unsafe_path"
    segs = (name[:-1] if name.endswith("/") else name).split("/")
    if any(s in ("", ".", "..") or len(s.encode("utf-8")) > 255 for s in segs):
        return None, "unsafe_path"
    mode = info.external_attr >> 16
    kind = stat.S_IFMT(mode)
    if kind == stat.S_IFLNK:
        return None, "symlink"
    if kind and kind not in (stat.S_IFREG, stat.S_IFDIR):
        return None, "special_file"
    if info.flag_bits & 0x1:
        return None, "encrypted"
    return segs, None


def _is_junk(segs: list[str]) -> bool:
    """Files that zip tools add on their own: skipped, never extracted."""
    return segs[0] == "__MACOSX" or segs[-1] in SKIP_NAMES or segs[-1].startswith("._")


def _name_key(path: str) -> str:
    """Comparison key for duplicates: case- and Unicode-normalisation-insensitive (as on macOS file systems)."""
    return unicodedata.normalize("NFC", path).casefold()


def _derive_id(name: str | None) -> str | None:
    """A pack id from an upload file name, None without a name. The same name always gives the same id (a re-upload
    is a new version, as for any id) and different names never give the same id (so they never become versions of
    one pack). Names made of letters, digits, spaces and _ . : - map directly ("My Avatar v2.zip" -> "My-Avatar-v2");
    any other name keeps its ASCII part (or "avatar") plus 8 hex digits of the SHA-256 of the whole name (a name of
    Chinese characters -> "avatar-<8 hex>", the same name followed by " v2" -> "v2-<8 hex>")."""
    if not name:
        return None
    stem = re.sub(r"\.zip$", "", os.path.basename(name.replace("\\", "/")), flags=re.I)
    stem = unicodedata.normalize("NFC", stem).strip()
    if not stem:
        return None
    ascii_part = re.sub(r"[^A-Za-z0-9_.:-]+", "-", stem).strip("-_.:")
    if re.fullmatch(r"[A-Za-z0-9_.: -]+", stem) and len(ascii_part) <= 120 and ID_RE.match(ascii_part):
        return ascii_part
    digest = hashlib.sha256(stem.casefold().encode("utf-8")).hexdigest()[:8]
    base = ascii_part[:100].rstrip("-_.:")
    return f"{base if base and ID_RE.match(base) else 'avatar'}-{digest}"


def _label_from_name(name: str | None) -> str | None:
    if not name:
        return None
    stem = re.sub(r"\.zip$", "", os.path.basename(name.replace("\\", "/")), flags=re.I).strip()
    return stem[:80] or None


def _clean_name(name: Any) -> str | None:
    """The upload's display name (never used as a path)."""
    if not isinstance(name, str) or not name.strip():
        return None
    return _display_name(os.path.basename(name.replace("\\", "/")).strip())[:200] or None


def _sums_text(hashes: dict[str, str]) -> str:
    """SHA256SUMS text (= rig2d.pack.sha256_listing): "<hex>  <path>" lines sorted by path."""
    return "".join(f"{hashes[p]}  {p}\n" for p in sorted(hashes))


# ---------------------------------------------------------------------------------------------- rects conversion

def normalize_rects(doc: dict) -> dict:
    """Converts the short rects form to the importer's: {"eyes": [x, y, w, h]} -> {"eyes": {"rect": [...]}};
    also a list of rects for several eye parts, "brows": [...], "overlays": {"name": [...]} and "poster": [...]
    (-> {"crop": [...]}). Other values are
    passed through unchanged (the importer reports anything malformed)."""
    out = dict(doc)
    eyes = out.get("eyes")
    if _is_rect(eyes):
        out["eyes"] = {"rect": eyes}
    elif isinstance(eyes, list) and eyes and all(_is_rect(e) for e in eyes):
        out["eyes"] = [{"rect": e} for e in eyes] if len(eyes) > 1 else {"rect": eyes[0]}
    for key in ("mouth", "brows"):
        if _is_rect(out.get(key)):
            out[key] = {"rect": out[key]}
    if isinstance(out.get("overlays"), dict):
        out["overlays"] = {k: ({"rect": v} if _is_rect(v) else v) for k, v in out["overlays"].items()}
    if _is_rect(out.get("poster")):   # "poster": [x, y, w, h] = the framing crop (docs/PACK_FORMAT.md 11)
        out["poster"] = {"crop": out["poster"]}
    return out


def _referenced_images(root: str, refs: list[tuple[str, str]], prefix: str) -> list[tuple[str, int, int, int]]:
    """(path, width, height, bit depth) of what load_pack will decode for these pack.json ".png" strings: one image
    per distinct string (load_pack decodes each string it meets once, nothing else, and nothing at all when pack.json
    is not valid JSON), resolved the way load_pack resolves it (symlinks followed, only inside `root`), so a local
    folder whose names alias one big file through symlinks counts it every time. `prefix` is root's place in the
    upload, for the file names in problems."""
    top = os.path.realpath(root)
    out = []
    for value in dict.fromkeys(v for _, v in refs):
        if "\x00" in value:
            continue   # not a path anything can open
        full = os.path.realpath(os.path.join(top, *value.split("/")))
        if os.path.commonpath([full, top]) != top:
            continue   # load_pack refuses it before reading
        info = _png_info(full)
        if info is not None:
            out.append((prefix + value, *info))
    return out


def _is_rect(v: Any) -> bool:
    """[x, y, w, h]: four numbers."""
    return isinstance(v, list) and len(v) == 4 and all(isinstance(c, (int, float)) and not isinstance(c, bool)
                                                       for c in v)


_RECTS_NAME_KEYS = frozenset({"id", "label", "name"})
_RECTS_SKIP_SECTIONS = frozenset({"expressions", "idle"})


def _rects_refs(doc: Any, path: str = "") -> Iterator[tuple[str, str]]:
    """(field, string) for every string in a rects document that can name a file (labels, ids and names excluded)."""
    if isinstance(doc, dict):
        for k, v in doc.items():
            if not isinstance(k, str) or k in _RECTS_NAME_KEYS or (not path and k in _RECTS_SKIP_SECTIONS):
                continue
            yield from _rects_refs(v, f"{path}.{k}" if path else k)
    elif isinstance(doc, list):
        for i, v in enumerate(doc):
            yield from _rects_refs(v, f"{path}[{i}]")
    elif isinstance(doc, str):
        yield path, doc


def _json_strings(doc: Any, path: str = "") -> Iterator[tuple[str, str]]:
    """(field, string) for every string value in a JSON document."""
    if isinstance(doc, dict):
        for k, v in doc.items():
            yield from _json_strings(v, f"{path}.{k}" if path else str(k))
    elif isinstance(doc, list):
        for i, v in enumerate(doc):
            yield from _json_strings(v, f"{path}[{i}]")
    elif isinstance(doc, str):
        yield path, doc


def _max_rect_area(doc: dict) -> int | None:
    """The largest part rect (w x h) of a normalized rects document, None when some part has no rect (the importer
    then derives it from the drawing, so it may be as large as the canvas)."""
    eyes = doc.get("eyes")
    parts = list(eyes) if isinstance(eyes, list) else ([eyes] if eyes is not None else [])
    parts += [doc[k] for k in ("mouth", "brows") if doc.get(k) is not None]
    if isinstance(doc.get("overlays"), dict):
        parts += list(doc["overlays"].values())
    areas = []
    for part in parts:
        rect = part.get("rect") if isinstance(part, dict) else None
        if not _is_rect(rect):
            return None
        areas.append(max(0, int(rect[2])) * max(0, int(rect[3])))
    return max(areas) if areas else None


def _unsafe_ref(value: str, dirs: list[str], top: str) -> bool:
    """A rects.json file name that could reach outside the upload: absolute, drive letters, backslashes, '..', or one
    that resolves (from any directory the importer may join it to) outside `top`."""
    if not value:
        return False
    if "\x00" in value or "\\" in value or value.startswith(("/", "~")) or re.match(r"^[A-Za-z]:", value):
        return True
    if any(seg in ("..", ".") for seg in value.split("/")):
        return True
    for d in dirs:
        full = os.path.normpath(os.path.join(d, value))
        if os.path.commonpath([full, top]) != top:
            return True
    return False


# ------------------------------------------------------------------------------------------------------ the store

class PackStore:
    """The pack library and its imports (see the module docstring)."""

    def __init__(self, data_dir: str | os.PathLike, limits: Limits | None = None,
                 local_path: str | os.PathLike | None = None, clock=time.time):
        self.limits = limits or Limits()
        self.clock = clock
        os.makedirs(os.fspath(data_dir), mode=0o700, exist_ok=True)
        self.data = os.path.realpath(os.fspath(data_dir))
        self.packs_dir = os.path.join(self.data, "packs")
        self.imports_dir = os.path.join(self.data, "imports")
        self.state_path = os.path.join(self.data, "state.json")
        self._lock_path = os.path.join(self.data, ".lock")
        for d in (self.packs_dir, self.imports_dir):
            os.makedirs(d, mode=0o700, exist_ok=True)
        self.local_path = os.fspath(local_path) if local_path else None
        self._lock = threading.RLock()
        self._depth = 0
        self._flock_fd: int | None = None
        self._imp_locks: dict[str, threading.Lock] = {}
        self._local_cache: tuple[tuple, dict] | None = None

    # ------------------------------------------------------------------ locking and state

    @contextlib.contextmanager
    def _locked(self) -> Iterator[None]:
        """The store lock: a thread lock, plus an flock on DATA/.lock at the outermost level (other processes)."""
        with self._lock:
            outer = self._depth == 0
            if outer and fcntl is not None:
                self._flock_fd = os.open(self._lock_path, os.O_RDWR | os.O_CREAT, 0o600)
                fcntl.flock(self._flock_fd, fcntl.LOCK_EX)
            self._depth += 1
            try:
                yield
            finally:
                self._depth -= 1
                if outer and self._flock_fd is not None:
                    fcntl.flock(self._flock_fd, fcntl.LOCK_UN)
                    os.close(self._flock_fd)
                    self._flock_fd = None

    def _load_state(self) -> dict:
        st = _read_json(self.state_path)
        if not isinstance(st, dict):
            st = {}
        st["format"] = STATE_FORMAT
        packs = st.get("packs")
        st["packs"] = {k: v for k, v in packs.items() if isinstance(k, str) and isinstance(v, dict)} \
            if isinstance(packs, dict) else {}
        a = st.get("active")
        if not (isinstance(a, dict) and isinstance(a.get("pack"), str) and ID_RE.match(a["pack"])
                and isinstance(a.get("version"), int) and not isinstance(a.get("version"), bool)):
            st["active"] = None
        return st

    def _save_state(self, st: dict) -> None:
        _write_json(self.state_path, st)

    def state(self) -> dict:
        """The whole state.json (a copy)."""
        with self._locked():
            return json.loads(json.dumps(self._load_state()))

    def update_state(self, key: str, value: Any) -> dict:
        """Sets one top-level state.json key owned by another module (motion settings, routing, ...) under the store
        lock, so writers never lose each other's changes. The store's own keys cannot be set this way."""
        if not isinstance(key, str) or not key or key in ("format", "active", "packs"):
            raise StoreError(problem("bad_request", detail=f"state.json 的「{key}」不能这样改。"), 400)
        with self._locked():
            st = self._load_state()
            st[key] = value
            self._save_state(st)
            return json.loads(json.dumps(st))

    # ------------------------------------------------------------------ library scanning

    def _pack_ids(self) -> list[str]:
        try:
            names = os.listdir(self.packs_dir)
        except OSError:
            return []
        return sorted((n for n in names if ID_RE.match(n) and _is_real_dir(os.path.join(self.packs_dir, n))),
                      key=lambda n: (n.casefold(), n))

    def _versions(self, pid: str) -> list[int]:
        if not isinstance(pid, str) or not ID_RE.match(pid):
            return []
        d = os.path.join(self.packs_dir, pid)
        try:
            names = os.listdir(d)
        except OSError:
            return []
        return sorted(int(n) for n in names if VERSION_RE.match(n) and _is_real_dir(os.path.join(d, n))
                      and os.path.isfile(os.path.join(d, n, "pack.json")))

    def _vdir(self, pid: str, n: int) -> str:
        return os.path.join(self.packs_dir, pid, str(n))

    def _find_id(self, pid: str) -> str | None:
        """The library id equal to `pid`, ignoring case (ids differing only by case share a directory on macOS)."""
        if not isinstance(pid, str) or not ID_RE.match(pid):
            return None
        key = pid.casefold()
        for existing in self._pack_ids():
            if existing.casefold() == key and self._versions(existing):
                return existing
        return None

    def _all_versions(self) -> list[tuple[str, int]]:
        return [(pid, n) for pid in self._pack_ids() for n in self._versions(pid)]

    def _meta(self, pid: str, n: int) -> dict:
        """A version's meta.json; minimal facts from pack.json when it is missing (a hand-made data dir)."""
        meta = _read_json(os.path.join(self._vdir(pid, n), "meta.json"))
        if isinstance(meta, dict) and meta.get("id") == pid:
            return meta
        pj = _read_json(os.path.join(self._vdir(pid, n), "pack.json")) or {}
        variants = pj.get("variants") if isinstance(pj.get("variants"), list) else []
        return {"id": pid, "version": n, "label": pj.get("label") or pid, "size": pj.get("size"),
                "variants": [{"id": v.get("id"), "label": v.get("label", v.get("id"))} for v in variants
                             if isinstance(v, dict)],
                "expressions": [], "bytes": _dir_bytes(self._vdir(pid, n)), "source": "upload", "warnings": []}

    def _active_raw(self, st: dict) -> tuple[str, int, str | None] | None:
        """The stored selection if it still exists: (pack, version, variant)."""
        a = st.get("active")
        if not a:
            return None
        pid, n = a["pack"], a["version"]
        if n == LOCAL_VERSION:
            info = self._local_info()
            return (pid, n, a.get("variant")) if info and info["summary"]["id"] == pid else None
        return (pid, n, a.get("variant")) if n in self._versions(pid) else None

    # ------------------------------------------------------------------ library: reading

    def _version_entry(self, pid: str, n: int, meta: dict, active: tuple | None) -> dict:
        return {"version": n, "label": meta.get("label", pid), "size": meta.get("size"),
                "bytes": meta.get("bytes", 0), "imported_at": meta.get("imported_at"), "name": meta.get("name"),
                "active": bool(active and active[0] == pid and active[1] == n)}

    def _pack_entry(self, pid: str, st: dict, active: tuple | None, versions: bool) -> dict | None:
        vs = self._versions(pid)
        if not vs:
            return None
        is_active = bool(active and active[0] == pid and active[1] in vs)
        chosen = active[1] if is_active else vs[-1]
        meta = self._meta(pid, chosen)
        metas = {n: (meta if n == chosen else self._meta(pid, n)) for n in vs}
        entry = {"id": pid, "label": meta.get("label", pid), "version": chosen, "latest": vs[-1],
                 "size": meta.get("size"), "variants": meta.get("variants", []),
                 "expressions": meta.get("expressions", []), "bytes": sum(m.get("bytes", 0) for m in metas.values()),
                 "source": meta.get("source", "upload"), "active": is_active,
                 "variant": (st["packs"].get(pid) or {}).get("variant"), "warnings": len(meta.get("warnings", []))}
        if versions:
            entry["versions"] = [self._version_entry(pid, n, metas[n], active) for n in reversed(vs)]
        return entry

    def _local_entry(self, active: tuple | None) -> dict | None:
        info = self._local_info()
        if not info:
            return None
        s = info["summary"]
        return {"id": s["id"], "label": s["label"], "version": LOCAL_VERSION, "latest": LOCAL_VERSION,
                "size": s["size"], "variants": s["variants"], "expressions": s["expressions"], "bytes": s["bytes"],
                "source": "local", "active": True, "variant": None, "warnings": len(info.get("warnings", []))}

    def packs(self, versions: bool = False) -> list[dict]:
        """The library, one entry per pack: {"id", "label", "version" (the active one, else the newest), "latest",
        "size", "variants", "expressions", "bytes" (all versions), "source" ("upload" | "placeholder" | "local"),
        "active", "variant" (the pack's remembered variant)} plus "versions" (newest first) when asked. The pack_path
        pack, when set and valid, is listed with source "local" and version 0."""
        with self._locked():
            st = self._load_state()
            active = self._active_raw(st)
            out = [e for e in (self._pack_entry(pid, st, active, versions) for pid in self._pack_ids()) if e]
        local = self._local_entry(active)
        if local:  # the pack_path setting overrides the library's selection: that is what the engine draws
            for e in out:
                e["active"] = False
            if versions:
                local["versions"] = []
            out.append(local)
        return out

    def pack(self, pid: str, version: int | None = None) -> dict:
        """One pack (the given version, else the active one, else the newest) with "versions" and the import
        "report": {"warnings": [P]}."""
        self._check_version(version)
        if version == LOCAL_VERSION or (version is None and self._find_id(pid) is None):
            info = self._local_info()
            if info and info["summary"]["id"] == pid:
                st = self._load_state()
                entry = self._local_entry(self._active_raw(st)) or {}
                return {**entry, "versions": [], "report": {"warnings": info["warnings"]}}
            raise StoreError(problem("unknown_pack", pack=pid, version=""), 404)
        with self._locked():
            real, n = self._resolve(pid, version)
            st = self._load_state()
            active = self._active_raw(st)
            entry = self._pack_entry(real, st, active, versions=True)
            meta = self._meta(real, n)
        entry.update({"version": n, "label": meta.get("label", real), "size": meta.get("size"),
                      "variants": meta.get("variants", []), "expressions": meta.get("expressions", []),
                      "source": meta.get("source", "upload"), "kind": meta.get("kind"), "name": meta.get("name"),
                      "imported_at": meta.get("imported_at"), "sha256": meta.get("sha256"),
                      "active": bool(active and active[0] == real and active[1] == n),
                      "report": {"warnings": meta.get("warnings", [])}})
        return entry

    @staticmethod
    def _check_version(version: Any) -> None:
        if version is not None and (isinstance(version, bool) or not isinstance(version, int) or version < 0):
            raise StoreError(problem("bad_request", detail="版本号要是非负整数。"), 400)

    def _resolve(self, pid: str, version: int | None) -> tuple[str, int]:
        self._check_version(version)
        real = self._find_id(pid)
        if real is None:
            raise StoreError(problem("unknown_pack", pack=pid, version=""), 404)
        vs = self._versions(real)
        if version is None:
            st = self._load_state()
            a = self._active_raw(st)
            return real, (a[1] if a and a[0] == real and a[1] in vs else vs[-1])
        if version not in vs:
            raise StoreError(problem("unknown_pack", pack=pid, version=f"的第 {version} 版"), 404)
        return real, version

    def pack_dir(self, pid: str, version: int | None = None) -> str:
        """A loadable pack directory (the version given, else the active one of that pack, else the newest)."""
        self._check_version(version)
        if version == LOCAL_VERSION or (version is None and self._find_id(pid) is None):
            info = self._local_info()
            if info and info["summary"]["id"] == pid:
                return info["dir"]
            raise StoreError(problem("unknown_pack", pack=pid, version=""), 404)
        with self._locked():
            real, n = self._resolve(pid, version)
            return self._vdir(real, n)

    def active(self) -> tuple[str, int, str, str | None] | None:
        """(pack id, version, pack dir, variant | None) of the current pack. When the stored selection no longer
        exists, the newest version of the same pack, else of the first pack in the library, else the local pack."""
        with self._locked():
            st = self._load_state()
            a = self._active_raw(st)
            if a and a[1] != LOCAL_VERSION:
                return a[0], a[1], self._vdir(a[0], a[1]), a[2]
            if not a:
                stored = st.get("active") or {}
                pid = self._find_id(stored["pack"]) if stored.get("pack") else None
                ids = ([pid] if pid else []) + self._pack_ids()
                for candidate in ids:
                    vs = self._versions(candidate)
                    if vs:
                        variant = (st["packs"].get(candidate) or {}).get("variant")
                        return candidate, vs[-1], self._vdir(candidate, vs[-1]), variant
        info = self._local_info()
        if info and (a is None or a[0] == info["summary"]["id"]):
            return info["summary"]["id"], LOCAL_VERSION, info["dir"], a[2] if a else None
        return None

    # ------------------------------------------------------------------ library: changing

    def set_active(self, pid: str, version: int | None = None, variant: str | None = None) -> dict:
        """Makes (pack, version, variant) the current pack, persisted at once. version None: the pack's newest version
        (also when an older version of it is current: "set as current" after importing a new version), so a caller
        that only changes the variant passes the current version; variant None: the variant last chosen for this pack
        (if it still exists), else the default. Returns the new selection."""
        self._check_version(version)
        local = None
        if version == LOCAL_VERSION or (version is None and isinstance(pid, str) and self._find_id(pid) is None):
            info = self._local_info()
            if info and info["summary"]["id"] == pid:
                local = info
            else:
                raise StoreError(problem("unknown_pack", pack=pid, version=""), 404)
        with self._locked():
            st = self._load_state()
            if local:
                real, n, variants = pid, LOCAL_VERSION, local["summary"]["variants"]
            else:
                real, n = self._resolve(pid, version)
                if version is None:
                    n = self._versions(real)[-1]
                variants = self._meta(real, n).get("variants", [])
            ids = [v.get("id") for v in variants if isinstance(v, dict)]
            if variant is not None and variant not in ids:
                raise StoreError(problem("unknown_variant", pack=real, variant=variant,
                                         variants=messages.join_names(ids)), 422)
            if variant is None:
                remembered = self._state_entry(st, real).get("variant")
                variant = remembered if remembered in ids else None
            st["active"] = {"pack": real, "version": n, "variant": variant}
            if not local:
                self._state_entry(st, real)["variant"] = variant
            self._save_state(st)
            log.info("active pack %s version %d variant %s", real, n, variant or "-")
            return dict(st["active"])

    def delete(self, pid: str, version: int | None = None) -> dict:
        """Deletes one version, or the whole pack (version None). The active version is refused, except when it is
        all that is left in the library (the last pack may be deleted; nothing is active afterwards). The pack_path
        pack is not stored and cannot be deleted. Returns {"pack", "deleted": [versions], "active": selection}."""
        self._check_version(version)
        if version == LOCAL_VERSION:
            raise StoreError(problem("local_not_stored"), 409)
        with self._locked():
            real = self._find_id(pid)
            if real is None:
                info = self._local_info()
                if info and info["summary"]["id"] == pid:
                    raise StoreError(problem("local_not_stored"), 409)
                raise StoreError(problem("unknown_pack", pack=pid, version=""), 404)
            vs = self._versions(real)
            if version is not None and version not in vs:
                raise StoreError(problem("unknown_pack", pack=pid, version=f"的第 {version} 版"), 404)
            targets = vs if version is None else [version]
            st = self._load_state()
            a = self._active_raw(st)
            clears_active = bool(a and a[0] == real and a[1] in targets)
            if clears_active and len(self._all_versions()) > len(targets):
                label = self._meta(real, a[1]).get("label", real)
                raise StoreError(problem("active_delete", label=label), 409)
            for n in targets:
                self._remove_tree(self._vdir(real, n))
            if not self._versions(real):
                self._remove_tree(os.path.join(self.packs_dir, real))
                self._forget_pack(st, real, max(vs) + 1)
            if clears_active:
                st["active"] = None
            self._save_state(st)
            log.info("deleted pack %s versions %s", real, ",".join(map(str, targets)))
            return {"pack": real, "deleted": targets, "active": st["active"]}

    @staticmethod
    def _state_entry(st: dict, pid: str) -> dict:
        """The state.json entry of pack `pid` ({"next", "variant"}), found ignoring case (ids differing only by case
        are one pack) and filed under `pid`; created when missing."""
        key = pid.casefold()
        for k in list(st["packs"]):
            if k != pid and k.casefold() == key:
                old = st["packs"].pop(k)
                if isinstance(old, dict) and pid not in st["packs"]:
                    st["packs"][pid] = old
        entry = st["packs"].get(pid)
        if not isinstance(entry, dict):
            entry = st["packs"][pid] = {}
        return entry

    @staticmethod
    def _next_number(entry: dict) -> int:
        n = entry.get("next")
        return n if isinstance(n, int) and not isinstance(n, bool) and n > 0 else 1

    def _forget_pack(self, st: dict, pid: str, next_n: int) -> None:
        """A pack whose last version is gone: only its next version number stays in state.json, so a later import of
        the same id never reuses a number (stats and logs record (pack, version))."""
        entry = self._state_entry(st, pid)
        st["packs"][pid] = {"next": max(next_n, self._next_number(entry))}

    def _remove_tree(self, path: str) -> None:
        """Removes a directory under DATA: renamed aside first (it disappears atomically), then deleted."""
        path = os.path.abspath(path)
        if os.path.commonpath([path, self.data]) != self.data or path == self.data:
            raise ValueError("refusing to remove a path outside the data directory")
        if not os.path.lexists(path):
            return
        if not _is_real_dir(path):
            os.unlink(path)
            return
        aside = os.path.join(os.path.dirname(path), f".del-{os.path.basename(path)}-{secrets.token_hex(4)}")
        os.rename(path, aside)
        shutil.rmtree(aside, ignore_errors=True)

    def _prune(self, pid: str, st: dict) -> list[int]:
        """Deletes the versions of `pid` beyond the newest `keep`, never the active one. Returns them."""
        vs = self._versions(pid)
        a = self._active_raw(st)
        keep = set(vs[-self.limits.keep:]) if self.limits.keep > 0 else set()
        if a and a[0] == pid:
            keep.add(a[1])
        removed = [n for n in vs if n not in keep]
        for n in removed:
            self._remove_tree(self._vdir(pid, n))
        if removed:
            log.info("pruned pack %s versions %s", pid, ",".join(map(str, removed)))
        return removed

    # ------------------------------------------------------------------ usage and cleanup

    def usage(self) -> dict:
        """{"bytes": library bytes, "limit": 1 GiB, "warn_at": 800 MiB, "near_full": bool, "staging": bytes in
        imports/, "packs": n, "versions": n}."""
        with self._locked():
            used = _dir_bytes(self.packs_dir)
            versions = self._all_versions()
            staging = _dir_bytes(self.imports_dir)
        return {"bytes": used, "limit": self.limits.total, "warn_at": self.limits.warn_total,
                "near_full": used >= self.limits.warn_total, "staging": staging,
                "packs": len({p for p, _ in versions}), "versions": len(versions)}

    def cleanup(self) -> dict:
        """Removes staging older than 24 h, versions beyond `keep` (never the active one) and leftovers of interrupted
        writes. Returns what it removed: {"imports", "versions": [[pack, n], ...], "temp"}."""
        now = self.clock()
        removed = {"imports": 0, "versions": [], "temp": 0}
        with self._locked():
            for name in sorted(os.listdir(self.imports_dir)):
                path = os.path.join(self.imports_dir, name)
                if IMPORT_RE.match(name) and _is_real_dir(path):
                    if now - self._import_created(path) > self.limits.staging_ttl_s:
                        self._remove_tree(path)
                        self._imp_locks.pop(name, None)
                        removed["imports"] += 1
                elif self._old(path, now):
                    self._remove_tree(path)
                    removed["temp"] += 1
            st = self._load_state()
            forgotten = False
            for name in sorted(os.listdir(self.packs_dir)):
                path = os.path.join(self.packs_dir, name)
                if not ID_RE.match(name) or not _is_real_dir(path):
                    if name.startswith(".") and self._old(path, now):
                        self._remove_tree(path)
                        removed["temp"] += 1
                    continue
                for entry in sorted(os.listdir(path)):
                    if entry.startswith(".") and self._old(os.path.join(path, entry), now):
                        self._remove_tree(os.path.join(path, entry))
                        removed["temp"] += 1
                pruned = self._prune(name, st)
                removed["versions"] += [[name, n] for n in pruned]
                if not os.listdir(path):
                    os.rmdir(path)
                    self._forget_pack(st, name, max(pruned, default=0) + 1)
                    forgotten = True
            for name in os.listdir(self.data):
                if name.startswith(".state.json.tmp-") and self._old(os.path.join(self.data, name), now):
                    os.unlink(os.path.join(self.data, name))
                    removed["temp"] += 1
            if removed["versions"] or forgotten:
                self._save_state(st)
        return removed

    def _old(self, path: str, now: float) -> bool:
        try:
            return now - os.lstat(path).st_mtime > TEMP_AGE_S
        except OSError:
            return False

    def _import_created(self, d: str) -> float:
        meta = _read_json(os.path.join(d, "meta.json"))
        if isinstance(meta, dict) and isinstance(meta.get("created"), (int, float)):
            return float(meta["created"])
        try:
            return os.lstat(d).st_mtime
        except OSError:
            return 0.0

    # ------------------------------------------------------------------ staging

    def _imp_lock(self, imp: str) -> threading.Lock:
        with self._lock:
            return self._imp_locks.setdefault(imp, threading.Lock())

    def _imp_dir(self, imp: Any) -> str:
        """The staging directory of an import id (validated: never a path the caller made up)."""
        if not isinstance(imp, str) or not IMPORT_RE.match(imp):
            raise ImportProblem(problem("unknown_import"), 404)
        d = os.path.join(self.imports_dir, imp)
        if not _is_real_dir(d):
            raise ImportProblem(problem("unknown_import"), 404)
        if self.clock() - self._import_created(d) > self.limits.staging_ttl_s:
            self._remove_tree(d)
            raise ImportProblem(problem("unknown_import"), 404)
        return d

    def _imp_meta(self, d: str) -> dict:
        meta = _read_json(os.path.join(d, "meta.json"))
        if not isinstance(meta, dict):
            raise ImportProblem(problem("unknown_import"), 404)
        return meta

    def _new_import(self, name: str | None, size: int | None, sha256: str | None, source: str = "upload",
                    capped: bool = True) -> str:
        with self._locked():
            now = self.clock()
            staged = []
            for entry in os.listdir(self.imports_dir):
                path = os.path.join(self.imports_dir, entry)
                if IMPORT_RE.match(entry) and _is_real_dir(path):
                    if now - self._import_created(path) > self.limits.staging_ttl_s:
                        self._remove_tree(path)
                    else:
                        staged.append(entry)
            if capped and len(staged) >= self.limits.imports:
                raise ImportProblem(problem("too_many_imports", got=len(staged)), 409)
            imp = secrets.token_hex(8)
            d = os.path.join(self.imports_dir, imp)
            os.mkdir(d, 0o700)
            _write_json(os.path.join(d, "meta.json"), {"import": imp, "name": name, "size": size, "sha256": sha256,
                                                      "source": source, "created": now, "state": "open"})
            return imp

    def import_begin(self, name: str | None = None, size: int | None = None, sha256: str | None = None) -> dict:
        """Starts a staged import. `size` (bytes) and `sha256` (hex) of the whole upload are optional and checked at
        finish when given. Returns {"import": id, "part_size": bytes}."""
        if size is not None and (isinstance(size, bool) or not isinstance(size, int) or size < 0):
            raise ImportProblem(problem("bad_request", detail="size 要是字节数（非负整数）。"), 400)
        if sha256 is not None and (not isinstance(sha256, str) or not re.match(r"^[0-9a-fA-F]{64}$", sha256)):
            raise ImportProblem(problem("bad_request", detail="sha256 要是 64 位十六进制。"), 400)
        if size is not None and size > self.limits.upload:
            raise ImportProblem(problem("too_big", got=size_text(size), limit=size_text(self.limits.upload)), 413)
        imp = self._new_import(_clean_name(name), size, sha256.lower() if sha256 else None)
        return {"import": imp, "part_size": self.limits.part_size}

    def _check_open(self, d: str) -> dict:
        meta = self._imp_meta(d)
        if meta.get("state") != "open":
            raise ImportProblem(problem("bad_request", detail="这次导入已经校验过了，不能再追加内容。"), 409)
        return meta

    def import_put_part(self, imp: str, n: int, data: bytes) -> dict:
        """Stores part `n` (0, 1, 2, ... in order; parts may also start at 1) of a chunked upload; sending a part
        again replaces it. Parts may have any size up to Limits.part_size (a client may send smaller chunks); their
        number is capped by Limits.parts and their total by Limits.upload. Returns {"received": bytes so far}."""
        d = self._imp_dir(imp)
        with self._imp_lock(imp):
            self._check_open(d)
            max_parts = self.limits.parts
            if isinstance(n, bool) or not isinstance(n, int) or not 0 <= n < max_parts:
                raise ImportProblem(problem("bad_request", detail=f"分块编号要在 0 到 {max_parts - 1} 之间。"), 400)
            data = bytes(data)
            if len(data) > self.limits.part_size:
                raise ImportProblem(problem("bad_request", detail=f"每块最多 {size_text(self.limits.part_size)}。"),
                                    413)
            if os.path.exists(os.path.join(d, "upload.zip")):
                raise ImportProblem(problem("bad_request", detail="这次导入已经整个上传过了，不能再分块追加。"), 409)
            parts = os.path.join(d, "parts")
            os.makedirs(parts, mode=0o700, exist_ok=True)
            name = f"{n:05d}.part"
            with os.scandir(parts) as it:
                others = sum(e.stat(follow_symlinks=False).st_size for e in it
                             if PART_RE.match(e.name) and e.name != name)
            if others + len(data) > self.limits.upload:
                raise ImportProblem(problem("too_big", got=size_text(others + len(data)),
                                            limit=size_text(self.limits.upload)), 413)
            _atomic_write(os.path.join(parts, name), data)
            return {"received": others + len(data)}

    def import_put_file(self, imp: str, data: bytes | bytearray | memoryview | BinaryIO) -> dict:
        """Stores the whole upload at once (bytes or a binary file object, read in chunks). Returns {"received"}."""
        d = self._imp_dir(imp)
        with self._imp_lock(imp):
            self._check_open(d)
            parts = os.path.join(d, "parts")
            if os.path.isdir(parts) and os.listdir(parts):
                raise ImportProblem(problem("bad_request", detail="这次导入已经在分块上传，不能再整个上传。"), 409)
            limit = self.limits.upload
            if isinstance(data, (bytes, bytearray, memoryview)):
                if len(data) > limit:
                    raise ImportProblem(problem("too_big", got=size_text(len(data)), limit=size_text(limit)), 413)
                _atomic_write(os.path.join(d, "upload.zip"), bytes(data))
                return {"received": len(data)}
            tmp = os.path.join(d, f"upload.zip.tmp-{secrets.token_hex(4)}")
            received = 0
            try:
                with open(tmp, "wb") as out:
                    while True:
                        chunk = data.read(COPY_CHUNK)
                        if not chunk:
                            break
                        received += len(chunk)
                        if received > limit:
                            raise ImportProblem(problem("too_big_stream", limit=size_text(limit)), 413)
                        out.write(chunk)
                    out.flush()
                    os.fsync(out.fileno())
                os.replace(tmp, os.path.join(d, "upload.zip"))
            finally:
                with contextlib.suppress(OSError):
                    os.unlink(tmp)
            return {"received": received}

    def import_discard(self, imp: str) -> None:
        """Drops a staged import (nothing reaches the library)."""
        if not isinstance(imp, str) or not IMPORT_RE.match(imp):
            raise ImportProblem(problem("unknown_import"), 404)
        d = os.path.join(self.imports_dir, imp)
        with self._imp_lock(imp):
            if _is_real_dir(d):
                self._remove_tree(d)
        with self._lock:
            self._imp_locks.pop(imp, None)

    def import_report(self, imp: str) -> dict:
        """The result of import_finish for this import: {"ok", "errors", "warnings", "summary"}."""
        d = self._imp_dir(imp)
        report = _read_json(os.path.join(d, "report.json"))
        if not isinstance(report, dict):
            raise ImportProblem(problem("import_not_ready"), 409)
        return report

    # ------------------------------------------------------------------ finish: check and build

    def import_finish(self, imp: str) -> dict:
        """Checks the upload and builds the candidate pack. Returns {"ok", "errors": [P], "warnings": [P],
        "summary": {"id", "id_from" ("pack" | "rects" | "name" | "generated"), "label", "size", "variants",
        "expressions", "kind", "exists" (the id is already in the library: a commit as new_version adds a version),
        "bytes", "name", "sha256"} | None}. Calling it again returns the same report."""
        d = self._imp_dir(imp)
        with self._imp_lock(imp):
            meta = self._imp_meta(d)
            if meta.get("state") != "open":
                return self.import_report(imp)
            report = self._finish(d, meta)
            _write_json(os.path.join(d, "report.json"), report)
            meta["state"] = "ready" if report["ok"] else "failed"
            _write_json(os.path.join(d, "meta.json"), meta)
            log.info("import %s checked: ok=%s errors=%s warnings=%d", imp, report["ok"],
                     ",".join(p["code"] for p in report["errors"]) or "-", len(report["warnings"]))
            return report

    def _finish(self, d: str, meta: dict) -> dict:
        errors: list[dict] = []
        warnings: list[dict] = []
        summary = None
        tree = os.path.join(d, "tree")
        try:
            zpath = self._assemble(d, meta)
            files = self._extract(zpath, d)
            os.unlink(zpath)
            kind, prefix = self._detect(files)
            images = self._check_images(tree, files)   # every file, before anything is decoded
            if kind == "pack":
                pack, extra = self._stage_pack(tree, prefix, d, files)
                id_from = "pack"
            else:
                pack, extra, id_from = self._stage_parts(tree, prefix, d, meta, files, images)
            candidate = os.path.join(d, "pack")
            summary = self._summary(pack, kind, candidate, meta.get("name"))
            summary["id_from"] = id_from
            warnings = extra + self.pack_warnings(pack, kind, prefix)
            used = _dir_bytes(self.packs_dir)
            if used + summary["bytes"] > self.limits.total:
                warnings.append(problem("library_tight", used=size_text(used), add=size_text(summary["bytes"]),
                                        limit=size_text(self.limits.total)))
            elif used + summary["bytes"] >= self.limits.warn_total:
                warnings.append(problem("library_near_full", used=size_text(used + summary["bytes"]),
                                        limit=size_text(self.limits.total)))
        except _Refuse as r:
            errors = r.problems[:MAX_PROBLEMS]
        except Exception as e:  # noqa: BLE001 - every failure must end as a plain problem, never a crash
            log.warning("import check failed unexpectedly: %s", type(e).__name__)
            errors = [messages.explain(e, scrub=[d, self.data])]
        finally:
            for name in ("tree", "tree.tmp", "parts", "upload.zip", "upload.zip.tmp", "pack.tmp"):
                path = os.path.join(d, name)
                if _is_real_dir(path):
                    self._remove_tree(path)
                elif os.path.lexists(path):
                    os.unlink(path)
        if errors:
            if os.path.lexists(os.path.join(d, "pack")):
                self._remove_tree(os.path.join(d, "pack"))
            summary = None
        return {"ok": not errors, "errors": errors, "warnings": warnings[:MAX_PROBLEMS], "summary": summary}

    def _assemble(self, d: str, meta: dict) -> str:
        """The upload as one file: parts are concatenated in order (each removed as soon as it is copied, so the
        upload never takes twice its size on disk); the declared size and sha256 are checked."""
        up = os.path.join(d, "upload.zip")
        parts = os.path.join(d, "parts")
        if _is_real_dir(parts):
            nums = sorted(int(m.group(1)) for m in (PART_RE.match(p) for p in os.listdir(parts)) if m)
            if nums:
                start = nums[0] if nums[0] in (0, 1) else 0
                expected = list(range(start, start + len(nums)))
                if nums != expected:
                    missing = next(n for n in range(start, nums[-1] + 1) if n not in nums)
                    raise _Refuse(problem("upload_incomplete", missing=missing))
                tmp = up + ".tmp"
                with open(tmp, "wb") as out:
                    for n in nums:
                        part = os.path.join(parts, f"{n:05d}.part")
                        with open(part, "rb") as src:
                            shutil.copyfileobj(src, out, COPY_CHUNK)
                        os.unlink(part)
                os.replace(tmp, up)
            self._remove_tree(parts)
        if not os.path.isfile(up):
            raise _Refuse(problem("empty_upload"))
        size = os.path.getsize(up)
        if size == 0:
            raise _Refuse(problem("empty_upload"))
        if size > self.limits.upload:
            raise _Refuse(problem("too_big", got=size_text(size), limit=size_text(self.limits.upload)))
        if isinstance(meta.get("size"), int) and meta["size"] != size:
            raise _Refuse(problem("upload_mismatch",
                                  what=f"收到 {size} 字节，应该是 {meta['size']} 字节"))
        if meta.get("sha256"):
            h = hashlib.sha256()
            with open(up, "rb") as fh:
                for chunk in iter(lambda: fh.read(COPY_CHUNK), b""):
                    h.update(chunk)
            if h.hexdigest() != meta["sha256"]:
                raise _Refuse(problem("upload_mismatch", what="校验和不同"))
        return up

    def _extract(self, zpath: str, d: str) -> list[str]:
        """Checks every zip entry, then extracts the files into d/tree (via d/tree.tmp). Returns the extracted
        relative paths. Refuses the whole zip on any unsafe entry; nothing is written outside d/tree.tmp."""
        lim = self.limits
        try:
            with open(zpath, "rb") as fh:
                _zip_index(fh, lim)    # bounds what zipfile.ZipFile below will parse and keep in memory
        except OSError:
            raise _Refuse(problem("not_zip")) from None
        try:
            zf = zipfile.ZipFile(zpath)
        except (zipfile.BadZipFile, zipfile.LargeZipFile, OSError, ValueError, EOFError, NotImplementedError):
            raise _Refuse(problem("not_zip")) from None
        with zf:
            infos = zf.infolist()
            if len(infos) > lim.entries:
                raise _Refuse(problem("too_many_files", got=len(infos), limit=lim.files))
            refused: list[dict] = []
            plan: list[tuple[zipfile.ZipInfo, list[str]]] = []
            file_keys: dict[str, str] = {}
            dir_keys: set[str] = set()
            total = 0
            for info in infos:
                segs, code = _member(info)
                if code:
                    refused.append(problem(code, _display_name(info.filename)))
                    continue
                if _is_junk(segs):
                    continue
                for i in range(1, len(segs)):
                    dir_keys.add(_name_key("/".join(segs[:i])))
                if info.is_dir():
                    dir_keys.add(_name_key("/".join(segs)))
                    continue
                key = _name_key("/".join(segs))
                if key in file_keys:
                    refused.append(problem("duplicate", _display_name(info.filename)))
                    continue
                file_keys[key] = info.filename
                total += info.file_size
                plan.append((info, segs))
            for key, name in file_keys.items():
                if key in dir_keys:
                    refused.append(problem("duplicate", _display_name(name)))
            if refused:
                raise _Refuse(refused)
            if not plan:
                raise _Refuse(problem("not_a_pack"))
            if len(plan) > lim.files:
                raise _Refuse(problem("too_many_files", got=len(plan), limit=lim.files))
            if total > lim.unpacked:
                raise _Refuse(problem("unpacked_too_big", got=size_text(total), limit=size_text(lim.unpacked)))
            free = shutil.disk_usage(d).free
            if free < total + 64 * MiB:
                raise _Refuse(problem("disk_full", need=size_text(total + 64 * MiB), free=size_text(free)))
            tmp = os.path.join(d, "tree.tmp")
            os.mkdir(tmp, 0o700)
            written = 0
            out_files = []
            for info, segs in plan:
                dest = os.path.join(tmp, *segs)
                os.makedirs(os.path.dirname(dest), mode=0o700, exist_ok=True)
                flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
                try:
                    fd = os.open(dest, flags, 0o600)
                except FileExistsError:
                    raise _Refuse(problem("duplicate", _display_name(info.filename))) from None
                n = 0
                try:
                    with os.fdopen(fd, "wb") as out, zf.open(info) as src:
                        while True:
                            chunk = src.read(COPY_CHUNK)
                            if not chunk:
                                break
                            n += len(chunk)
                            written += len(chunk)
                            if n > info.file_size:
                                raise _Refuse(problem("zip_corrupt", _display_name(info.filename)))
                            if written > lim.unpacked:
                                raise _Refuse(problem("unpacked_too_big", got=size_text(written),
                                                      limit=size_text(lim.unpacked)))
                            out.write(chunk)
                except (zipfile.BadZipFile, zlib.error, EOFError, OSError, NotImplementedError, RuntimeError,
                        ValueError):
                    raise _Refuse(problem("zip_corrupt", _display_name(info.filename))) from None
                if n != info.file_size:
                    raise _Refuse(problem("zip_corrupt", _display_name(info.filename)))
                out_files.append("/".join(segs))
            os.rename(tmp, os.path.join(d, "tree"))
            return sorted(out_files)

    def _detect(self, files: list[str]) -> tuple[str, str]:
        """("pack" | "parts", folder prefix inside the zip: "" or "name/")."""
        fileset = set(files)
        for marker, kind in (("pack.json", "pack"), ("rects.json", "parts")):
            if marker in fileset:
                return kind, ""
        tops = sorted({f.split("/", 1)[0] for f in files if "/" in f})
        for marker, kind in (("pack.json", "pack"), ("rects.json", "parts")):
            found = [t for t in tops if f"{t}/{marker}" in fileset]
            if len(found) == 1:
                return kind, found[0] + "/"
            if len(found) > 1:
                raise _Refuse(problem("several_packs", names=messages.join_names(found[:5])))
        for marker in ("pack.json", "rects.json"):
            deep = [f for f in files if f.endswith("/" + marker)]
            if deep:
                raise _Refuse(problem("too_deep", _display_name(min(deep, key=len))))
        looks_like_parts = any(re.match(r"^(?:[^/]+/){0,2}(?:base|eyes\d*_[^/]+|mouth_[^/]+)\.png$", f, re.I)
                               for f in files)
        raise _Refuse(problem("missing_rects" if looks_like_parts else "not_a_pack"))

    def _png_table(self, tree: str, files: list[str]) -> list[tuple[str, int, int, int]]:
        """(path, width, height, bit depth) of every file that starts with the PNG signature, from the IHDR."""
        table = []
        for rel in files:
            info = _png_info(os.path.join(tree, *rel.split("/")))
            if info is not None:
                table.append((rel, *info))
        return table

    def _check_sides(self, images: list[tuple[str, int, int, int]]) -> None:
        """No PNG side above Limits.side (before anything is decoded)."""
        refused = [problem("image_too_big", rel, what=messages.image_name(messages.describe_file(rel)),
                           got=messages.dims(w, h), limit=self.limits.side)
                   for rel, w, h, _ in images if w > self.limits.side or h > self.limits.side]
        if refused:
            raise _Refuse(refused)

    def _check_images(self, tree: str, files: list[str]) -> list[tuple[str, int, int, int]]:
        """Every extracted file that starts with the PNG signature, whatever its name (decode_png decodes anything with
        the signature, and rects.json may name any file): its IHDR is read before any image is decoded and no side may
        exceed Limits.side. Returns the table for _check_memory."""
        images = self._png_table(tree, files)
        self._check_sides(images)
        return images

    @staticmethod
    def _check_text_sizes(root: str, prefix: str, names: tuple[str, ...]) -> None:
        """The description files are read whole and parsed into memory (by the store, load_pack and the importer):
        a few KB normally, so anything above MAX_TEXT_BYTES is refused before it is read (a 2 MB zip can hold a
        300 MB SHA256SUMS that would take about 1 GB as a dict)."""
        for name in names:
            try:
                size = os.stat(os.path.join(root, name)).st_size
            except OSError:
                continue   # missing: reported by whoever needs it
            if size > MAX_TEXT_BYTES:
                raise _Refuse(problem("text_too_big", prefix + name, got=size_text(size),
                                      limit=size_text(MAX_TEXT_BYTES)))

    def _check_memory(self, images: list[tuple[str, int, int, int]], kind: str, outputs: int = 0) -> int:
        """Refuses an upload whose decoding is estimated to need more than Limits.memory: every image decoded and kept
        as RGBA, plus the extra room the largest single decode needs (much more for 16-bit PNGs), plus for parts the
        importer's output pack (`outputs` pixels, loaded twice). Returns the estimate (bytes)."""
        def extra(depth: int) -> int:
            return DECODE_EXTRA_BPP_16 if depth > 8 else DECODE_EXTRA_BPP_8

        decoded = DECODE_OVERHEAD + DECODED_BPP * sum(w * h for _, w, h, _ in images) + OUTPUT_BPP * outputs
        peak = max((extra(depth) * w * h for _, w, h, depth in images), default=0)
        estimate = decoded + peak
        if estimate <= self.limits.memory:
            return estimate
        deep = sorted((img for img in images if img[3] > 8), key=lambda img: -img[1] * img[2])
        as_8bit = decoded + max((DECODE_EXTRA_BPP_8 * w * h for _, w, h, _ in images), default=0)
        file = None
        if deep and as_8bit <= self.limits.memory:
            file = deep[0][0]
            fix = messages.memory_fix("16bit", file=file, n=len(deep))
        else:
            fix = messages.memory_fix("parts" if kind == "parts" else "pack")
        raise _Refuse(problem("too_many_pixels", file, got=size_text(estimate), limit=size_text(self.limits.memory),
                              fix=fix))

    def _spelling_problems(self, refs: Iterable[tuple[str, str]], dirs: list[str], tree: str, files: list[str],
                           where: str, where_file: str) -> list[dict]:
        """File names in pack.json / rects.json that match an uploaded file only up to case or Unicode normalisation.
        A case-insensitive file system (macOS) would open the file anyway and a case-sensitive one (Linux) would not,
        so these are refused on every system with the same plain message."""
        exact = set(files)
        by_key: dict[str, str] = {}
        for f in files:
            by_key.setdefault(_name_key(f), f)
        out: list[dict] = []
        seen: set[str] = set()
        for _, value in refs:
            if not isinstance(value, str) or not value or "\x00" in value or value in seen:
                continue
            cands = []
            for base in dirs:
                rel = os.path.relpath(os.path.normpath(os.path.join(base, *value.split("/"))), tree)
                rel = rel.replace(os.sep, "/")
                if rel != ".." and not rel.startswith("../"):
                    cands.append(rel)
            if not cands or any(c in exact for c in cands):
                continue
            actual = next((by_key[_name_key(c)] for c in cands if _name_key(c) in by_key), None)
            if actual is not None:
                seen.add(value)
                out.append(problem("name_case", where_file, where=where, got=_display_name(value),
                                   actual=_display_name(actual)))
        return out[:MAX_PROBLEMS]

    def _stage_pack(self, tree: str, prefix: str, d: str, files: list[str]) -> tuple[Any, list[dict]]:
        """A ready pack: validated by load_pack where it was extracted, then exactly the files it references are
        copied into d/pack with a fresh SHA256SUMS (verified to describe the same content)."""
        from .pack import PackError, load_pack
        root = os.path.join(tree, *prefix.rstrip("/").split("/")) if prefix else tree
        self._check_text_sizes(root, prefix, ("pack.json", "SHA256SUMS"))
        pj_doc = _read_json(os.path.join(root, "pack.json"))   # unreadable JSON: load_pack reports it
        refs = [(f, v) for f, v in _json_strings(pj_doc) if v.lower().endswith(".png")]
        spelled = self._spelling_problems(refs, [root], tree, files, "pack.json", prefix + "pack.json")
        if spelled:
            raise _Refuse(spelled)
        used = _referenced_images(root, refs, prefix)
        self._check_sides(used)
        self._check_memory(used, "pack")
        try:
            pack = load_pack(root)
        except PackError as e:
            raise _Refuse(messages.explain(e, "pack", scrub=[tree, d, self.data], prefix=prefix)) from None
        keys: dict[str, str] = {}
        for rel in pack.files:   # one file under two spellings (the check above covers uploads; this is the guard)
            other = keys.setdefault(_name_key(rel), rel)
            if other != rel:
                raise _Refuse(problem("name_case", prefix + "pack.json", where="pack.json", got=_display_name(rel),
                                      actual=_display_name(prefix + other)))
        tmp = os.path.join(d, "pack.tmp")
        os.mkdir(tmp, 0o700)
        hashes = {}
        for rel in pack.files:
            src = os.path.join(root, *rel.split("/"))
            dst = os.path.join(tmp, *rel.split("/"))
            os.makedirs(os.path.dirname(dst), mode=0o700, exist_ok=True)
            h = hashlib.sha256()
            with open(src, "rb") as fin, open(dst, "xb") as fout:
                for chunk in iter(lambda: fin.read(COPY_CHUNK), b""):
                    h.update(chunk)
                    fout.write(chunk)
            hashes[rel] = h.hexdigest()
        listing = _sums_text(hashes)
        if hashlib.sha256(listing.encode()).hexdigest() != pack.sha256:
            raise _Refuse(problem("unknown", detail="copied pack differs from the checked one"))
        with open(os.path.join(tmp, "SHA256SUMS"), "w", encoding="utf-8") as fh:
            fh.write(listing)
        os.rename(tmp, os.path.join(d, "pack"))
        used = {prefix + f for f in pack.files}
        unused = [f for f in files if f.startswith(prefix) and f.lower().endswith(".png") and f not in used]
        extra = [problem("unused_files", unused[0], count=len(unused))] if unused else []
        return pack, extra

    def _stage_parts(self, tree: str, prefix: str, d: str, meta: dict, files: list[str],
                     images: list[tuple[str, int, int, int]]) -> tuple[Any, list[dict], str]:
        """Parts: rects.json (short form converted) + base.png + sprites built into d/pack by rig2d.importer.
        Returns (pack, warnings, where the id came from: "rects" | "name" | "generated")."""
        root = os.path.join(tree, *prefix.rstrip("/").split("/")) if prefix else tree
        rects_file = prefix + "rects.json"
        rects_path = os.path.join(root, "rects.json")
        self._check_text_sizes(root, prefix, ("rects.json",))
        try:
            with open(rects_path, "rb") as fh:
                doc = json.loads(fh.read().decode("utf-8-sig"))
        except UnicodeDecodeError:
            raise _Refuse(problem("bad_json", rects_file, detail="要用 UTF-8 编码保存")) from None
        except json.JSONDecodeError as e:
            raise _Refuse(problem("bad_json", rects_file, detail=f"第 {e.lineno} 行第 {e.colno} 列附近")) from None
        if not isinstance(doc, dict):
            raise _Refuse(problem("bad_json", rects_file, detail="最外层要是 {...} 对象"))
        for key, part in (("eyes", "眼睛"), ("mouth", "嘴"), ("brows", "眉毛")):
            v = doc.get(key)
            if isinstance(v, list) and v and all(isinstance(c, (int, float)) and not isinstance(c, bool) for c in v) \
                    and len(v) != 4:
                raise _Refuse(problem("rect_invalid", rects_file, part=part, got=json.dumps(v)))
        doc = normalize_rects(doc)
        fileset = set(files)
        # names are matched exactly (as listed in the zip), never through the file system's case folding
        sprites = os.path.join(root, "sprites")
        has_sprites = any(f.startswith(prefix + "sprites/") for f in files)
        sprite_dir = sprites if has_sprites and _is_real_dir(sprites) else root
        sprite_rel = prefix + ("sprites/" if sprite_dir == sprites else "")
        base_rel = prefix + "base.png" if prefix + "base.png" in fileset else sprite_rel + "base.png"
        base = os.path.join(tree, *base_rel.split("/"))
        refused = []
        if base_rel not in fileset:
            refused.append(problem("missing_base", prefix + "base.png"))
        refused += self._missing_sprites(doc, sprite_dir, sprite_rel)
        top = os.path.realpath(root)
        for field, value in _rects_refs(doc):
            if _unsafe_ref(value, [root, sprite_dir], top):
                refused.append(problem("unsafe_path", rects_file))
                break
        if refused:
            raise _Refuse(refused)
        spelled = self._spelling_problems(_rects_refs(doc), [root, sprite_dir], tree, files, "rects.json", rects_file)
        if spelled:
            raise _Refuse(spelled)
        mine = [img for img in images if img[0].startswith(prefix)]
        self._check_memory(mine, "parts", self._parts_outputs(doc, mine, base_rel, [root, sprite_dir], tree))
        normalized = os.path.join(root, NORMALIZED_RECTS)
        with open(normalized, "w", encoding="utf-8") as fh:
            json.dump(doc, fh, ensure_ascii=False)
        pack_id, id_from = None, "rects"
        if not isinstance(doc.get("id"), str):
            pack_id, id_from = _derive_id(meta.get("name")), "name"
            if pack_id is None:   # no file name at all: a fresh id, never an existing pack's
                pack_id, id_from = f"avatar-{secrets.token_hex(4)}", "generated"
        label = None if isinstance(doc.get("label"), str) and doc["label"] else \
            (_label_from_name(meta.get("name")) or pack_id or doc.get("id"))
        from .importer import ImportFailure, build
        from .pack import PackError
        try:
            pack = build(base, sprite_dir, normalized, os.path.join(d, "pack"), pack_id=pack_id, label=label)
        except (ImportFailure, PackError) as e:
            raise _Refuse(messages.explain(e, "parts", scrub=[tree, d, self.data], prefix=prefix)) from None
        return pack, [], id_from

    @staticmethod
    def _parts_outputs(doc: dict, images: list[tuple[str, int, int, int]], base_rel: str, dirs: list[str],
                       tree: str) -> int:
        """Pixels of the pack rig2d.importer will write for these parts (an upper bound): the base, variant bases and
        rig masks at full size; every other image cut down to its part's rect, bounded here by the largest rect in
        rects.json (by the canvas when a part has no rect and the importer derives it from the drawing)."""
        px = {rel: w * h for rel, w, h, _ in images}
        canvas = px.get(base_rel) or max(px.values(), default=0)
        cap = _max_rect_area(doc)
        cap = canvas if cap is None else min(cap, canvas)
        full = {base_rel}
        for field, value in _rects_refs(doc):
            if re.search(r"(?:^|\.)base$", field) or "mask" in field:
                for d in dirs:
                    rel = os.path.relpath(os.path.normpath(os.path.join(d, *value.split("/"))), tree)
                    full.add(rel.replace(os.sep, "/"))
        return sum(n if rel in full else min(n, cap) for rel, n in px.items())

    def _missing_sprites(self, doc: dict, sprite_dir: str, sprite_rel: str) -> list[dict]:
        """The required eye and mouth sprites of the simple layout (one eye part named "eyes", sprites found by file
        name), all reported at once; layouts that name their files in rects.json are left to the importer."""
        out = []
        try:
            flat = set(os.listdir(sprite_dir))
        except OSError:
            return out

        def has(prefix: str, name: str) -> bool:
            sub = os.path.join(sprite_dir, prefix)
            return f"{prefix}_{name}.png" in flat or (prefix in flat and _is_real_dir(sub)
                                                      and f"{name}.png" in os.listdir(sub))

        eyes = doc.get("eyes", {})
        if isinstance(eyes, dict) and "states" not in eyes and eyes.get("name", "eyes") == "eyes":
            missing = [s for s in ("open", "half", "closed") if not has("eyes", s)]
            if missing:
                out.append(problem("missing_eyes", sprite_rel + f"eyes_{missing[0]}.png", missing=messages.join_names(
                    f"{messages.EYE_STATE_NAMES[s]}（eyes_{s}.png）" for s in missing)))
        mouth = doc.get("mouth", {})
        if isinstance(mouth, dict) and "shapes" not in mouth:
            missing = [s for s in ("X", "A", "I", "U", "E", "O") if not has("mouth", s)]
            if missing:
                out.append(problem("missing_mouth", sprite_rel + f"mouth_{missing[0]}.png",
                                   missing=messages.join_names(f"嘴型『{s}』（mouth_{s}.png）" for s in missing)))
        return out

    # ------------------------------------------------------------------ summary and warnings

    @staticmethod
    def _expressions(pack: Any) -> list[str]:
        """The contract expressions the engine will advertise for this pack (rig2d.animator decides)."""
        from .animator import Animator
        return list(Animator(pack, fps=25, seed=0).supported_expressions())

    def _summary(self, pack: Any, kind: str, directory: str, name: str | None) -> dict:
        return {"id": pack.id, "label": pack.label, "size": list(pack.size),
                "variants": [dict(v) for v in pack.variants], "expressions": self._expressions(pack), "kind": kind,
                "exists": self._find_id(pack.id) is not None, "bytes": _dir_bytes(directory), "name": name,
                "sha256": pack.sha256}

    def pack_warnings(self, pack: Any, kind: str, prefix: str = "") -> list[dict]:
        """Warnings about a loaded pack: a canvas above the working size, sprites without transparency, eye states
        whose drawings do not line up, and contract expressions the pack cannot show."""
        warnings = []
        w, h = pack.size
        if max(w, h) > self.limits.work_side:
            warnings.append(problem("scaled_copy", got=messages.dims(w, h), limit=self.limits.work_side))
        warnings += self._alpha_warnings(pack, kind, prefix)
        warnings += self._eye_warnings(pack)
        supported = self._expressions(pack)
        missing = [e for e in CONTRACT_EXPRESSIONS if e not in supported]
        if missing:
            needs = messages.EXPRESSION_NEEDS["parts" if kind == "parts" else "pack"]
            groups: dict[str, list[str]] = {}
            for e in missing:
                groups.setdefault(needs.get(e, ""), []).append(e)
            no = "；".join(messages.expression_list(names) + (f"（要有{need}）" if need else "")
                          for need, names in groups.items())
            warnings.append(problem("expressions", yes=messages.expression_list(supported) or "无", no=no))
        return warnings

    @staticmethod
    def _alpha_warnings(pack: Any, kind: str, prefix: str) -> list[dict]:
        """One warning per part kind whose sprites are fully opaque (they would show as boxes)."""
        groups: dict[str, list[tuple[str, str]]] = {}

        def add(group: str, item: str, path: str) -> None:
            img = pack.image(path)
            if img.ndim == 3 and img.shape[2] == 4 and int(img[..., 3].min()) == 255:
                groups.setdefault(group, []).append((item, path))

        def scan(parts: dict) -> None:
            for eye in parts.get("eyes", []) if isinstance(parts.get("eyes"), list) else []:
                for state, path in eye.get("states", {}).items():
                    add("眼睛图", messages.EYE_STATE_NAMES.get(state, state), path)
            for shape, path in (parts.get("mouth") or {}).get("shapes", {}).items():
                add("嘴型图", shape, path)
            for state, path in (parts.get("brows") or {}).get("states", {}).items():
                add("眉毛图", state, path)
            for name, o in (parts.get("overlays") or {}).items():
                add("叠加图", name, o["image"])

        for i in range(len(pack.variants)):
            scan(pack.variant_parts(i))
        out = []
        for group, items in groups.items():
            names = list(dict.fromkeys(item for item, _ in items))
            file = (prefix + items[0][1]) if kind != "parts" else None
            out.append(problem("no_alpha", file, what=f"{group}（{messages.join_names(names)}）"))
        return out

    @staticmethod
    def _eye_warnings(pack: Any) -> list[dict]:
        """Half/closed eye drawings whose left or right edge is far from the open eye's: the blink would jump."""
        import numpy as np
        out = []
        for eye in pack.spec["parts"]["eyes"]:
            rect_w = eye["rect"][2]

            def edges(state: str) -> tuple[int, int] | None:
                path = eye["states"].get(state)
                if not path:
                    return None
                cols = np.nonzero((pack.image(path)[..., 3] >= 32).any(axis=0))[0]
                return (int(cols[0]), int(cols[-1])) if len(cols) else None

            ref = edges("open")
            if ref is None:
                continue
            limit = max(EYE_BOUNDS_MIN_PX, EYE_BOUNDS_FRAC * rect_w)
            for state in ("half", "closed"):
                e = edges(state)
                if e is None:
                    continue
                diff = max(abs(e[0] - ref[0]), abs(e[1] - ref[1]))
                if diff > limit:
                    out.append(problem("eye_bounds", state=messages.EYE_STATE_NAMES[state], px=diff))
        return out

    # ------------------------------------------------------------------ commit

    def import_commit(self, imp: str, as_: str = "new_version", pack: str | None = None,
                      activate: bool = False) -> dict:
        """Moves a checked import into the library. as_="new_version": the next version of `pack` (default: the
        pack's own id; created when it does not exist); as_="new_pack": a new pack id (`pack`, or the pack's id with
        -2, -3, ... appended when taken). The new version becomes active when `activate` is set or nothing was
        active. Returns {"pack", "version", "activated", "removed": [pruned versions], "warnings": [P]}."""
        if as_ not in ("new_version", "new_pack"):
            raise ImportProblem(problem("bad_request", detail="as 只能是 new_version 或 new_pack。"), 400)
        if pack is not None and (not isinstance(pack, str) or not ID_RE.match(pack)):
            raise ImportProblem(problem("invalid_id", got=json.dumps(pack, ensure_ascii=False)), 400)
        d = self._imp_dir(imp)
        with self._imp_lock(imp), self._locked():
            meta = self._imp_meta(d)
            report = _read_json(os.path.join(d, "report.json"))
            candidate = os.path.join(d, "pack")
            if meta.get("state") != "ready" or not isinstance(report, dict) or not report.get("ok") \
                    or not _is_real_dir(candidate):
                raise ImportProblem(problem("import_not_ready"), 409)
            result = self._commit(candidate, report, meta, as_, pack, activate)
            self._remove_tree(d)
        with self._lock:
            self._imp_locks.pop(imp, None)
        return result

    def _commit(self, candidate: str, report: dict, meta: dict, as_: str, pack: str | None,
                activate: bool) -> dict:
        summary = dict(report["summary"])
        src_id = summary["id"]
        if as_ == "new_version":
            target = self._find_id(pack or src_id) or (pack or src_id)
        elif pack is not None:
            if self._find_id(pack):
                raise ImportProblem(problem("id_taken", pack=pack), 409)
            target = pack
        else:
            target = self._unique_id(src_id)
        sha = summary.get("sha256")
        if target != src_id:
            sha = self._rewrite_id(candidate, target)
        add = _dir_bytes(candidate)
        used = _dir_bytes(self.packs_dir)
        st = self._load_state()
        existing = self._versions(target)
        a = self._active_raw(st)
        # versions this commit will prune: the oldest beyond keep-1 (the new one takes a slot), never the active one
        keep_old = set(existing[-(self.limits.keep - 1):]) if self.limits.keep > 1 else set()
        prunable = sum(_dir_bytes(self._vdir(target, n)) for n in existing
                       if n not in keep_old and not (a and a[0] == target and a[1] == n))
        if used + add - prunable > self.limits.total:
            raise ImportProblem(problem("library_full", used=size_text(used), add=size_text(add),
                                        limit=size_text(self.limits.total)), 422)
        nothing_to_show = not self._all_versions() and a is None
        info = self._state_entry(st, target)
        n = max([self._next_number(info)] + [v + 1 for v in existing])
        pdir = os.path.join(self.packs_dir, target)
        os.makedirs(pdir, mode=0o700, exist_ok=True)
        tmp = os.path.join(pdir, f".{n}.tmp-{secrets.token_hex(4)}")
        os.rename(candidate, tmp)
        now = self.clock()
        version_meta = {
            "id": target, "version": n, "label": summary.get("label", target), "size": summary.get("size"),
            "variants": summary.get("variants", []), "expressions": summary.get("expressions", []),
            "bytes": add, "kind": summary.get("kind"), "source": meta.get("source", "upload"),
            "name": meta.get("name"), "imported_at": _now_iso(now), "imported": now, "sha256": sha,
            "warnings": report.get("warnings", []),
        }
        _write_json(os.path.join(tmp, "meta.json"), version_meta)
        os.rename(tmp, os.path.join(pdir, str(n)))
        _fsync_dir(pdir)
        info["next"] = n + 1
        activated = bool(activate or nothing_to_show)
        if activated:
            remembered = info.get("variant")
            ids = [v.get("id") for v in summary.get("variants", []) if isinstance(v, dict)]
            st["active"] = {"pack": target, "version": n, "variant": remembered if remembered in ids else None}
            info["variant"] = st["active"]["variant"]
        self._save_state(st)
        removed = self._prune(target, st)
        warnings = []
        if removed:
            warnings.append(problem("pruned", keep=self.limits.keep,
                                    versions="、".join(f"第 {v} 版" for v in removed)))
        used_after = _dir_bytes(self.packs_dir)
        if used_after >= self.limits.warn_total:
            warnings.append(problem("library_near_full", used=size_text(used_after),
                                    limit=size_text(self.limits.total)))
        log.info("committed pack %s version %d (%d bytes, activated=%s, pruned=%s)", target, n, add, activated,
                 ",".join(map(str, removed)) or "-")
        return {"pack": target, "version": n, "activated": activated, "removed": removed, "warnings": warnings}

    def _unique_id(self, base: str) -> str:
        if not self._find_id(base):
            return base
        stem = re.sub(r"-\d+$", "", base)[:120] or "avatar"
        for i in range(2, 10000):
            candidate = f"{stem}-{i}"
            if not self._find_id(candidate):
                return candidate
        return f"{stem}-{secrets.token_hex(4)}"

    @staticmethod
    def _rewrite_id(candidate: str, new_id: str) -> str:
        """Sets pack.json's id in a candidate pack and refreshes SHA256SUMS; returns the new pack sha256."""
        pj = os.path.join(candidate, "pack.json")
        with open(pj, "rb") as fh:
            doc = json.loads(fh.read().decode("utf-8"))
        doc["id"] = new_id
        data = (json.dumps(doc, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        _atomic_write(pj, data, 0o600)
        sums_path = os.path.join(candidate, "SHA256SUMS")
        hashes = {}
        with open(sums_path, encoding="utf-8") as fh:
            for line in fh:
                m = re.match(r"^([0-9a-f]{64}) [ *](.+)$", line.rstrip("\n"))
                if m:
                    hashes[m.group(2)] = m.group(1)
        hashes["pack.json"] = hashlib.sha256(data).hexdigest()
        listing = _sums_text(hashes)
        _atomic_write(sums_path, listing.encode("utf-8"), 0o600)
        return hashlib.sha256(listing.encode()).hexdigest()

    # ------------------------------------------------------------------ one-call import

    def import_zip(self, data: bytes | bytearray | memoryview | str | os.PathLike | BinaryIO,
                   name: str | None = None, as_: str = "new_version", pack: str | None = None,
                   activate: bool = False) -> dict:
        """Stage, check and commit an upload in one call (the raw POST /packs route). `data` is the zip as bytes, a
        path, or a binary file object. Nothing is committed when there is any error. Returns {"ok", "pack",
        "version", "activated", "removed", "errors": [P], "warnings": [P], "summary"}."""
        result: dict = {"ok": False, "pack": None, "version": None, "activated": False, "removed": [],
                        "errors": [], "warnings": [], "summary": None}
        size = None
        if isinstance(data, (str, os.PathLike)):
            path = os.fspath(data)
            name = name or os.path.basename(path)
            try:
                size = os.path.getsize(path)
            except OSError:
                result["errors"] = [problem("empty_upload")]
                return result
        elif isinstance(data, (bytes, bytearray, memoryview)):
            size = len(data)
        imp = None
        try:
            imp = self.import_begin(name, size)["import"]
            if isinstance(data, (str, os.PathLike)):
                with open(os.fspath(data), "rb") as fh:
                    self.import_put_file(imp, fh)
            else:
                self.import_put_file(imp, data)
            report = self.import_finish(imp)
            result.update(errors=report["errors"], warnings=list(report["warnings"]), summary=report["summary"])
            if report["ok"]:
                c = self.import_commit(imp, as_=as_, pack=pack, activate=activate)
                imp = None
                result.update(ok=True, pack=c["pack"], version=c["version"], activated=c["activated"],
                              removed=c["removed"])
                result["warnings"] += c["warnings"]
                result["summary"] = dict(result["summary"], id=c["pack"])
        except StoreError as e:
            result["errors"] = e.problems
            result["ok"] = False
        finally:
            if imp is not None:
                with contextlib.suppress(StoreError):
                    self.import_discard(imp)
        return result

    # ------------------------------------------------------------------ the pack_path setting

    def check_local(self, path: str | os.PathLike | None) -> dict:
        """Validates a local pack directory (the pack_path setting): {"ok", "errors", "warnings", "summary"}."""
        result: dict = {"ok": False, "errors": [], "warnings": [], "summary": None}
        raw = os.fspath(path) if path else ""
        p = os.path.expanduser(raw) if raw else ""
        if not p or not os.path.isabs(p):
            result["errors"] = [problem("local_relative")]
            return result
        if not os.path.exists(p):
            result["errors"] = [problem("local_missing")]
            return result
        if not os.path.isdir(p):
            result["errors"] = [problem("local_not_dir")]
            return result
        if not os.path.isfile(os.path.join(p, "pack.json")):
            code = "local_parts" if os.path.isfile(os.path.join(p, "rects.json")) else "local_not_pack"
            result["errors"] = [problem(code)]
            return result
        real = os.path.realpath(p)
        try:
            # every regular file, hidden folders included: load_pack opens whatever pack.json names (it resolves
            # symlinks but only inside the folder, and every such target is a regular file this walk visits)
            files = []
            for root, dirs, names in os.walk(real):
                dirs.sort()
                for n in sorted(names):
                    files.append(os.path.relpath(os.path.join(root, n), real).replace(os.sep, "/"))
                    if len(files) > self.limits.entries:
                        raise _Refuse(problem("local_too_many_files", limit=self.limits.entries))
            self._check_images(real, files)
            self._check_text_sizes(real, "", ("pack.json", "SHA256SUMS"))
            pj_doc = _read_json(os.path.join(real, "pack.json"))
            refs = [(f, v) for f, v in _json_strings(pj_doc) if v.lower().endswith(".png")]
            spelled = self._spelling_problems(refs, [real], real, files, "pack.json", "pack.json")
            if spelled:
                raise _Refuse(spelled)
            used = _referenced_images(real, refs, "")
            self._check_sides(used)
            self._check_memory(used, "local")
            from .pack import PackError, load_pack
            try:
                pack = load_pack(real)
            except PackError as e:
                raise _Refuse(messages.explain(e, "local", scrub=[real, p])) from None
            summary = {"id": pack.id, "label": pack.label, "size": list(pack.size),
                       "variants": [dict(v) for v in pack.variants], "expressions": self._expressions(pack),
                       "kind": "local", "id_from": "pack", "exists": self._find_id(pack.id) is not None,
                       "bytes": sum(os.path.getsize(os.path.join(real, *f.split("/"))) for f in pack.files),
                       "name": None, "sha256": pack.sha256}
            result.update(ok=True, summary=summary, warnings=self.pack_warnings(pack, "local"))
        except _Refuse as r:
            result["errors"] = r.problems[:MAX_PROBLEMS]
        except Exception as e:  # noqa: BLE001
            result["errors"] = [messages.explain(e, "local", scrub=[real, p])]
        return result

    def _local_info(self) -> dict | None:
        """check_local of the pack_path setting, cached until pack.json changes; None when unset or invalid."""
        if not self.local_path:
            return None
        p = os.path.expanduser(self.local_path)
        try:
            st = os.stat(os.path.join(p, "pack.json"))
        except OSError:
            return None
        key = (os.path.realpath(p), st.st_mtime_ns, st.st_size)
        cached = self._local_cache
        if cached is None or cached[0] != key:
            res = self.check_local(p)
            res["dir"] = os.path.realpath(p)
            self._local_cache = cached = (key, res)
        return cached[1] if cached[1]["ok"] else None

    # ------------------------------------------------------------------ placeholder

    def ensure_placeholder(self) -> str | None:
        """When the library is empty, generates the abstract geometric placeholder (rig2d.placeholder, built by
        rig2d.importer) as pack "placeholder" and makes it active. Returns the active pack id (or None)."""
        with self._locked():
            if self._all_versions():
                a = self.active()
                return a[0] if a else None
            imp = self._new_import("placeholder", None, None, source="placeholder", capped=False)
            d = os.path.join(self.imports_dir, imp)
            try:
                from .importer import build
                from .placeholder import write
                src = os.path.join(d, "src")
                write(src, "portrait")  # the shape of a 448x768 call (docs/PACK_FORMAT.md 11)
                pack = build(os.path.join(src, "base.png"), os.path.join(src, "sprites"),
                             os.path.join(src, "rects.json"), os.path.join(d, "pack"), pack_id=PLACEHOLDER_ID,
                             label=PLACEHOLDER_LABEL)
                report = {"ok": True, "errors": [], "warnings": [],
                          "summary": self._summary(pack, "parts", os.path.join(d, "pack"), None)}
                meta = self._imp_meta(d)
                self._remove_tree(src)
                activate = self._active_raw(self._load_state()) is None
                result = self._commit(os.path.join(d, "pack"), report, meta, "new_version", None, activate)
                log.info("generated the placeholder pack (version %d)", result["version"])
                return PLACEHOLDER_ID if activate else (self.active() or (None,))[0]
            finally:
                self._remove_tree(d)
