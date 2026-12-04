#!/bin/bash
# Build an extension for every platform its manifest names and pack it: dist/<id>-<version>.tar.gz (+ its sha256).
#   ./scripts/package.sh <id>          the extension is extensions/<id>/
# Install on the hub's machine: personad extension install file:/path/to/<id>-<version>.tar.gz
set -euo pipefail
cd "$(dirname "$0")/.."
id="${1:?usage: scripts/package.sh <extension id>}"
id="${id%/}"; id="${id#extensions/}"
src="extensions/$id"
manifest=$(scripts/manifest.py path "$id")
version=$(scripts/manifest.py version "$id")
out="dist/$id"
rm -rf "${out:?}" && mkdir -p "$out/bin"
# The manifest goes in under both names, without source-only tags/replaces/icon (scripts/manifest.py packaged).
# Hubs from before the rename to extensions (nwverse/persona#1844) read only persona-plugin.json, newer ones
# prefer persona-extension.json, and
# hubs from before tags (nwverse/persona#2424) refuse a manifest with them. Only persona-extension.json is committed;
# stop writing persona-plugin.json once the compatibility period ends (docs/reference.md, "Compatibility").
scripts/manifest.py packaged "$id" >"$out/persona-extension.json"
cp "$out/persona-extension.json" "$out/persona-plugin.json"
# Package source-owned assets (icons and their licenses) alongside skills, instructions, looks and translations.
for extra in skills assistant looks assets l10n; do
  [ -d "$src/$extra" ] && cp -R "$src/$extra" "$out/"
done
# Offline Web UI bundles (web/static/<page_id>/ and web/privileged/<page_id>/): validate strict isolation,
# safety constraints, and per-file (path, sha256, bytes) manifests without touching assets/ or extensions without web/.
if [ -e "$src/web" ] || [ -L "$src/web" ]; then
  python3 -I - "$src" "$out" "$id" <<'PY'
import base64
import hashlib
import json
import os
import pathlib
import posixpath
import re
import stat
import sys

src = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
ext_id = sys.argv[3]
web_root = src / "web"

ALLOWED_TIERS = ("static", "privileged")
ALLOWED_CLIENTS = {"web", "ios", "mac", "android"}
PAGE_ID_RE = re.compile(r"^[a-z0-9][a-z0-9-]{0,63}$")
TEXT_EXTS = {".html", ".htm", ".css", ".js", ".mjs", ".cjs", ".json", ".svg", ".txt", ".xml"}
CODE_EXTS = {".html", ".htm", ".css", ".js", ".mjs", ".cjs"}
PNG_MAGIC = b"\x89PNG\r\n\x1a\n"

REMOTE_URL_RE = re.compile(r"(?:https?|wss?|ftp)://|(?:src|href)\s*=\s*['\"]\s*//|url\(\s*['\"]?\s*//", re.IGNORECASE)
CROSS_LAYER_RE = re.compile(
    r"\.\./|\.\.\\|(?<![a-zA-Z0-9_-])(?:/?assets/|/?web/(?:static|privileged)/|web/(?:static|privileged)\b)",
    re.IGNORECASE,
)
DATA_URI_RE = re.compile(
    r"(?<![a-zA-Z0-9_-])data:([a-zA-Z0-9.+-]+/[a-zA-Z0-9.+-]+(?:;[a-zA-Z0-9.=+-]+)*)?,([^'\"`\s)]*)",
    re.IGNORECASE,
)

FORBIDDEN_COMMON = (
    ("eval()", re.compile(r"\beval\s*\(")),
    ("new Function", re.compile(r"\bnew\s+Function\b")),
    ("WebAssembly", re.compile(r"\bWebAssembly\b")),
    ("<form>", re.compile(r"<\s*form\b", re.IGNORECASE)),
    ("<input type=password>", re.compile(r"<\s*input\b[^>]*\btype\s*=\s*['\"]?password\b", re.IGNORECASE)),
    ("<iframe>/<object>/<embed>", re.compile(r"<\s*(?:iframe|object|embed)\b", re.IGNORECASE)),
    ("document.write()", re.compile(r"\bdocument\.write\s*\(")),
    ("innerHTML/outerHTML/insertAdjacentHTML", re.compile(r"\b(?:innerHTML|outerHTML|insertAdjacentHTML)\b")),
    ("Canvas drawImage()", re.compile(r"\bdrawImage\s*\(")),
    ("XMLHttpRequest/WebSocket/EventSource/importScripts/sendBeacon", re.compile(r"\b(?:XMLHttpRequest|WebSocket|EventSource|importScripts|sendBeacon)\b")),
)
FORBIDDEN_STATIC_ONLY = (
    ("fetch()", re.compile(r"\bfetch\s*\(")),
    ("synchronous layout reads", re.compile(r"\b(?:getBoundingClientRect|offsetWidth|offsetHeight|clientWidth|clientHeight)\b")),
)


def fail(msg):
    raise SystemExit(f"web bundle check failed ({ext_id}): {msg}")


def is_junk(name):
    return name.startswith(".") or name == "__pycache__" or name.endswith(("~", ".pyc"))


def no_dup_keys(pairs):
    seen = set()
    for k, _ in pairs:
        if k in seen:
            raise ValueError(f"duplicate JSON key {k!r}")
        seen.add(k)
    return dict(pairs)


if web_root.is_symlink() or not web_root.is_dir():
    fail("web/ must be a regular directory (not a symlink or file)")

assets_out = out / "assets"
if assets_out.exists():
    for leaked in (assets_out / "web", assets_out / "web-manifest.json"):
        if leaked.exists() or leaked.is_symlink():
            fail(f"web bundle files must not leak into assets/: found {leaked.relative_to(out)}")

seen_page_ids = {}
bundle_count = 0

for entry in sorted(os.scandir(web_root), key=lambda e: e.name):
    if entry.is_symlink():
        fail(f"symlink not allowed under web/: web/{entry.name}")
    if entry.name not in ALLOWED_TIERS or not entry.is_dir(follow_symlinks=False):
        fail(f"web/ may only contain static/ and privileged/ directories, found web/{entry.name}")

for tier in ALLOWED_TIERS:
    tier_dir = web_root / tier
    if not tier_dir.exists():
        continue
    for page_entry in sorted(os.scandir(tier_dir), key=lambda e: e.name):
        page_id = page_entry.name
        if page_entry.is_symlink():
            fail(f"symlink not allowed: web/{tier}/{page_id}")
        if is_junk(page_id) or not PAGE_ID_RE.fullmatch(page_id):
            fail(f"invalid web bundle page id: web/{tier}/{page_id}")
        if not page_entry.is_dir(follow_symlinks=False):
            fail(f"web/{tier}/{page_id} must be a directory")
        if page_id in seen_page_ids:
            fail(f"duplicate web bundle page id {page_id!r} across {seen_page_ids[page_id]} and {tier}")
        seen_page_ids[page_id] = tier
        bundle_count += 1

        bundle_src = tier_dir / page_id
        payload = {}
        manifest_holder = [None]

        def walk_bundle(cur_dir):
            for item in sorted(os.scandir(cur_dir), key=lambda e: e.name):
                name = item.name
                full = pathlib.Path(item.path)
                rel = full.relative_to(bundle_src).as_posix()
                if item.is_symlink():
                    fail(f"symlink not allowed in web/{tier}/{page_id}: {rel}")
                if is_junk(name):
                    fail(f"junk or hidden entry not allowed in web/{tier}/{page_id}: {rel}")
                if rel in ("", ".", "..") or rel.startswith("/") or ".." in rel.split("/") or posixpath.normpath(rel) != rel:
                    fail(f"invalid path in web/{tier}/{page_id}: {rel}")
                st = os.lstat(full)
                if stat.S_ISDIR(st.st_mode):
                    walk_bundle(full)
                elif stat.S_ISREG(st.st_mode):
                    if rel == "web-manifest.json":
                        manifest_holder[0] = full
                    else:
                        payload[rel] = full.read_bytes()
                else:
                    fail(f"non-regular file not allowed in web/{tier}/{page_id}: {rel}")

        walk_bundle(bundle_src)
        source_manifest_path = manifest_holder[0]

        if not payload:
            fail(f"web/{tier}/{page_id} contains no bundle files")

        # Static security and isolation checks across all bundle files.
        for rel in sorted(payload):
            data = payload[rel]
            ext = pathlib.Path(rel).suffix.lower()
            if ext not in TEXT_EXTS:
                continue
            try:
                text = data.decode("utf-8")
            except UnicodeDecodeError as exc:
                fail(f"web/{tier}/{page_id}/{rel} is not valid UTF-8: {exc}")
            if REMOTE_URL_RE.search(text):
                fail(f"remote URL forbidden in web/{tier}/{page_id}/{rel}")
            if CROSS_LAYER_RE.search(text):
                fail(f"cross-layer or parent-traversal reference forbidden in web/{tier}/{page_id}/{rel}")
            for match in DATA_URI_RE.finditer(text):
                meta = (match.group(1) or "").lower()
                b64 = match.group(2) or ""
                if meta != "image/png;base64":
                    fail(f"unverified data URI forbidden in web/{tier}/{page_id}/{rel}: data:{meta},...")
                try:
                    raw = base64.b64decode(b64, validate=True)
                except Exception as exc:
                    fail(f"invalid base64 PNG data URI in web/{tier}/{page_id}/{rel}: {exc}")
                if not raw.startswith(PNG_MAGIC):
                    fail(f"data:image/png payload failed PNG header verification in web/{tier}/{page_id}/{rel}")
            if ext in CODE_EXTS:
                for label, pattern in FORBIDDEN_COMMON:
                    if pattern.search(text):
                        fail(f"forbidden pattern {label} in web/{tier}/{page_id}/{rel}")
                if tier == "static":
                    for label, pattern in FORBIDDEN_STATIC_ONLY:
                        if pattern.search(text):
                            fail(f"forbidden static-tier pattern {label} in web/{tier}/{page_id}/{rel}")

        computed_files = [
            {
                "path": rel,
                "sha256": hashlib.sha256(payload[rel]).hexdigest(),
                "bytes": len(payload[rel]),
            }
            for rel in sorted(payload)
        ]

        entry_file = "index.html"
        clients = ["web"]
        fallback_ui = ext_id

        if source_manifest_path is not None:
            try:
                declared = json.loads(source_manifest_path.read_text(encoding="utf-8"), object_pairs_hook=no_dup_keys)
            except (ValueError, OSError) as exc:
                fail(f"invalid web/{tier}/{page_id}/web-manifest.json: {exc}")
            if not isinstance(declared, dict):
                fail(f"web/{tier}/{page_id}/web-manifest.json must be a JSON object")
            if declared.get("schema_version") != 1:
                fail(f"web/{tier}/{page_id}/web-manifest.json schema_version must be 1")
            if declared.get("id") != page_id:
                fail(f"web/{tier}/{page_id}/web-manifest.json id mismatch: {declared.get('id')!r}")
            if declared.get("tier") != tier:
                fail(f"web/{tier}/{page_id}/web-manifest.json tier mismatch: {declared.get('tier')!r}")
            entry_file = declared.get("entry")
            if not isinstance(entry_file, str) or entry_file not in payload:
                fail(f"web/{tier}/{page_id}/web-manifest.json entry {entry_file!r} is missing from bundle")
            clients = declared.get("clients")
            if (
                not isinstance(clients, list)
                or not clients
                or any(not isinstance(c, str) or c not in ALLOWED_CLIENTS for c in clients)
                or len(set(clients)) != len(clients)
            ):
                fail(f"web/{tier}/{page_id}/web-manifest.json has invalid clients: {clients!r}")
            fallback_ui = declared.get("fallback_ui")
            if not isinstance(fallback_ui, str) or not fallback_ui.strip():
                fail(f"web/{tier}/{page_id}/web-manifest.json fallback_ui must be a non-empty string")
            declared_files = declared.get("files")
            if declared_files != computed_files:
                declared_paths = [f.get("path") for f in declared_files] if isinstance(declared_files, list) else []
                computed_paths = [f["path"] for f in computed_files]
                extra_files = sorted(set(computed_paths) - set(declared_paths))
                missing_files = sorted(set(declared_paths) - set(computed_paths))
                if extra_files:
                    fail(f"unregistered file(s) in web/{tier}/{page_id}: {', '.join(extra_files)}")
                if missing_files:
                    fail(f"declared file(s) missing in web/{tier}/{page_id}: {', '.join(missing_files)}")
                fail(f"web/{tier}/{page_id}/web-manifest.json files digest/bytes/order mismatch")
        elif entry_file not in payload:
            fail(f"web/{tier}/{page_id} is missing required entry file {entry_file}")

        manifest_obj = {
            "schema_version": 1,
            "id": page_id,
            "tier": tier,
            "entry": entry_file,
            "clients": clients,
            "fallback_ui": fallback_ui,
            "files": computed_files,
        }

        bundle_out = out / "web" / tier / page_id
        bundle_out.mkdir(parents=True, exist_ok=True)
        for rel in sorted(payload):
            dest = bundle_out / rel
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(payload[rel])
            os.chmod(dest, 0o644)
        manifest_dest = bundle_out / "web-manifest.json"
        manifest_dest.write_text(json.dumps(manifest_obj, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        os.chmod(manifest_dest, 0o644)

        # Verify output bundle directory contains only registered files plus web-manifest.json.
        emitted = sorted(
            p.relative_to(bundle_out).as_posix()
            for p in bundle_out.rglob("*")
            if p.is_file()
        )
        expected = sorted([f["path"] for f in computed_files] + ["web-manifest.json"])
        if emitted != expected:
            fail(f"packaged web/{tier}/{page_id} file inventory mismatch: {emitted} != {expected}")

if bundle_count == 0:
    fail("web/ directory exists but contains no web/<tier>/<page_id>/ bundles")
PY
fi
# Native TypeScript source packages ship the import-free bundle and its verified digest.
if python3 -I -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1])).get("runtime", {}).get("mode") == "deno" else 1)' "$manifest"; then
  # A clean checkout has no build output. Compile through the extension's locked
  # public dependencies, not a pre-existing local bundle or an untracked SDK edit.
  if [ ! -x "$src/node_modules/.bin/esbuild" ]; then
    npm --prefix sdk/ts ci --ignore-scripts --registry=https://registry.npmjs.org --no-audit --no-fund
    npm --prefix "$src" ci --ignore-scripts --registry=https://registry.npmjs.org --no-audit --no-fund
  fi
  npm --prefix "$src" run build:source
  python3 -I - "$src" "$out" <<'PY'
import hashlib, json, pathlib, sys
src, out = map(pathlib.Path, sys.argv[1:])
m = json.loads((src / "persona-extension.json").read_text())
source = m["runtime"]["source"]
bundle = src / source["bundle"]
data = bundle.read_bytes()
if not data or hashlib.sha256(data).hexdigest() != source["sha256"]:
    raise SystemExit("source bundle digest does not match the manifest")
for name in ("persona-extension.json", "persona-plugin.json"):
    (out / name).write_bytes((out / name).read_bytes())
target = out / source["bundle"]
target.parent.mkdir(parents=True, exist_ok=True)
target.write_bytes(data)
PY
fi
# A Python extension (a requirements.txt next to its manifest) runs from its source as it is: the launcher in bin/, the
# program in src/ and the hash-locked requirements.txt it installs itself on first start. Not its tests; caches
# (__pycache__, *.pyc) and editor leftovers stay out, files are 0644 and launchers 0755.
if [ -f "$src/requirements.txt" ]; then
  cp -R "$src/bin" "$src/src" "$out/"
  cp "$src/requirements.txt" "$out/"
  python3 -I - "$out" <<'PY'
import os, shutil, sys
out = sys.argv[1]
for top in ("bin", "src", "skills", "assistant"):
    for dirpath, dirs, files in os.walk(os.path.join(out, top), topdown=True):
        for name in [n for n in dirs + files if n.startswith(".") or n.endswith(("~", ".pyc")) or n == "__pycache__"]:
            p = os.path.join(dirpath, name)
            shutil.rmtree(p) if os.path.isdir(p) else os.remove(p)
            if name in dirs:
                dirs.remove(name)
        for name in files:
            p = os.path.join(dirpath, name)
            if os.path.exists(p):
                os.chmod(p, 0o755 if top == "bin" else 0o644)
PY
fi
# A declarative extension (no runtime: skills, prompts, themes, a pack…) has no program to build. A command that is a
# string (a Python launcher) has none either: only a platform map is built with Go.
# -I: with -c, Python would otherwise put the cwd (repo root, an untrusted PR tree in CI) first on sys.path,
# letting a planted json.py shadow the stdlib module. The snippet uses only stdlib json/sys and an explicit argv path.
python3 -I -c 'import json,sys;c=json.load(open(sys.argv[1])).get("runtime", {}).get("command", {});[print(k, v) for k, v in (c.items() if isinstance(c, dict) else [])]' "$manifest" |
while read -r plat path; do
  # In the extension's own module (extensions/<id>/go.mod): there is none at the repository root.
  build_env=(GOOS="${plat%-*}" GOARCH="${plat#*-}" CGO_ENABLED=0)
  case "$id:$plat" in
    agent-bypass-allow:darwin-*|ats:darwin-*) build_env+=(GOTOOLCHAIN=go1.26.11) ;;
  esac
  env "${build_env[@]}" go -C "$src" build -trimpath -ldflags "-s -w" -o "$PWD/$out/$path" .
done
# A skill's programs (contributes.skills[].programs, nwverse/persona#16265): one build per platform the manifest names,
# darwin, linux or windows, at the package path it gives (the hub hands each computer its own platform's at
# skills/<dir>/bin/<name>). The program is the module's cmd/<name> when there is one, its root package otherwise.
python3 -I -c 'import json,sys
for s in json.load(open(sys.argv[1])).get("contributes", {}).get("skills", []):
    for name, c in sorted((s.get("programs") or {}).items()):
        for plat, path in sorted(c.items()):
            print(name, plat, path)' "$manifest" |
while read -r name plat path; do
  pkg=.
  [ -d "$src/cmd/$name" ] && pkg="./cmd/$name"
  env GOOS="${plat%-*}" GOARCH="${plat#*-}" CGO_ENABLED=0 go -C "$src" build -trimpath -ldflags "-s -w" -o "$PWD/$out/$path" "$pkg"
done
rmdir "$out/bin" 2>/dev/null || true # nothing built: no empty bin/ in the package
# No macOS/editor junk in the archive. COPYFILE_DISABLE/--no-xattrs only suppress AppleDouble ._* entries and
# xattr records tar synthesizes itself; junk already in the source tree (._* files, .DS_Store, __pycache__/)
# would be copied verbatim, and a stray ._* at the top level is a second top-level entry, so the hub finds no
# manifest. Exclude by basename at every depth (manifest.py check rejects the same names under skills/assistant).
COPYFILE_DISABLE=1 tar --no-xattrs \
  --exclude='._*' --exclude=.DS_Store --exclude=__pycache__ \
  -C dist -czf "dist/$id-$version.tar.gz" "$id"
(cd dist && sha256sum "$id-$version.tar.gz" | tee "$id-$version.tar.gz.sha256")
