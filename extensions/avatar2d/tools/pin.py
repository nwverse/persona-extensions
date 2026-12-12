#!/usr/bin/env python3
"""Write requirements.txt: the engine's dependencies, every package pinned with the SHA-256 of every file of its release.

    python3 tools/pin.py > requirements.txt          (run from extensions/avatar2d/)

The program installs requirements.txt on first start with `pip install --require-hashes --only-binary=:all:` into its
data directory (src/avatar2d/deps.py), so the code that runs is fixed by this file. This tool builds it from PyPI's
JSON API (https://pypi.org/pypi/<name>/<version>/json):

  * TOP below is what the engine imports, pinned by hand.
  * Their dependencies, and theirs, are read from each release's metadata (requires_dist) and evaluated for every
    Python and platform the extension supports (PYTHONS x PLATFORMS). A dependency nobody pins gets the newest final
    release that satisfies every dependent's specifier, supports each Python it is needed on and has a wheel for each
    platform it is needed on (pip runs with --only-binary=:all:).
  * A dependency needed on some Pythons only (async-timeout, typing_extensions) gets a python_version marker covering
    exactly those, so pip skips it elsewhere.
  * Every file of the chosen release is hashed, wheels for platforms the extension does not run on and the sdist too,
    so the file reads the same wherever it is generated.
  * The header names the oldest macOS and glibc on which every package has a wheel pip can pick (some pins need a
    recent system: opencv-python-headless 5.1 ships macOS 15 wheels only, livekit 1.2.1 manylinux_2_28 only).
    src/avatar2d/deps.py repeats these floors in the message for a hub pip finds no wheels for; keep them in step.

Standard library only, apart from the `packaging` library for PEP 440/508 (the copy vendored in pip when the
stand-alone one is not installed). Needs network access to pypi.org; writes nothing but standard output.
"""
import argparse
import json
import sys
import textwrap
import urllib.request

try:
    from packaging.requirements import Requirement
    from packaging.specifiers import SpecifierSet
    from packaging.utils import canonicalize_name
    from packaging.version import Version
except ImportError:  # the copy every pip carries
    from pip._vendor.packaging.requirements import Requirement
    from pip._vendor.packaging.specifiers import SpecifierSet
    from pip._vendor.packaging.utils import canonicalize_name
    from pip._vendor.packaging.version import Version

# What rig2d (the engine, src/rig2d) imports. NOT livekit-agents: the engine vendors its avatar runner (lkavatar.py).
TOP = {
    "livekit": "1.2.1",                    # LiveKit's Python SDK (rooms, tracks and the avatar data streams)
    "numpy": "2.2.6",                      # the last numpy for Python 3.10 (2.3 needs 3.11)
    "opencv-python-headless": "5.1.0.95",  # image compositing and the mesh warp
    "aiohttp": "3.14.5",                   # the engine's HTTP servers
}
# The Pythons src/avatar2d/deps.py accepts ([3.10, 3.14)) and the hub platforms the extension supports.
PYTHONS = ("3.10", "3.11", "3.12", "3.13")
PLATFORMS = (("darwin", "arm64"), ("darwin", "x86_64"), ("linux", "x86_64"), ("linux", "aarch64"))
ENVS = tuple((py, os_, machine) for py in PYTHONS for os_, machine in PLATFORMS)
PYPI = "https://pypi.org/pypi"
TIMEOUT = 60


_cache = {}


def fetch(path):
    """PyPI's JSON for a project ("<name>") or one release ("<name>/<version>"), fetched once per run."""
    if path not in _cache:
        with urllib.request.urlopen("%s/%s/json" % (PYPI, path), timeout=TIMEOUT) as r:
            _cache[path] = json.load(r)
    return _cache[path]


def environment(env):
    """The PEP 508 marker environment of one (python, os, machine) the extension runs on."""
    py, os_, machine = env
    return {
        "python_version": py, "python_full_version": py + ".0", "implementation_name": "cpython",
        "implementation_version": py + ".0", "platform_python_implementation": "CPython",
        "sys_platform": os_, "platform_system": {"darwin": "Darwin", "linux": "Linux"}[os_],
        "platform_machine": machine, "os_name": "posix", "platform_release": "", "platform_version": "",
        "extra": "",
    }


def _macos_arch_fits(plat, machine):
    """Whether a macosx_<major>_<minor>_<arch> tag runs on machine. The arch is everything after the version, since
    x86_64 itself has an underscore (rsplit would read "64")."""
    parts = plat.split("_")
    if len(parts) < 4 or parts[0] != "macosx":
        return False
    arch = "_".join(parts[3:])
    return arch in (machine, "universal2") or (machine == "x86_64" and arch in ("intel", "universal"))


def wheel_fits(filename, env):
    """Whether pip could install this wheel on env: its Python tag, ABI and platform."""
    py, os_, machine = env
    parts = filename[:-len(".whl")].split("-")
    if len(parts) < 5:
        return False
    pytags, abis, plats = parts[-3].split("."), parts[-2].split("."), parts[-1].split(".")
    minor = int(py.split(".")[1])
    py_ok = False
    for tag in pytags:
        if tag in ("py3", "py2.py3") or tag == "py3%d" % minor:
            py_ok = True
        elif tag.startswith("cp3") and tag[3:].isdigit():
            have = int(tag[3:])
            if have == minor or ("abi3" in abis and have <= minor):
                py_ok = True
    if not py_ok:
        return False
    for plat in plats:
        if plat == "any":
            return True
        if os_ == "darwin" and _macos_arch_fits(plat, machine):
            return True
        if os_ == "linux" and plat.startswith("manylinux") and plat.endswith("_" + machine):
            return True
    return False


def release_fits(release_files, pythons, envs):
    """A release pip can install everywhere it is needed: requires_python admits each Python, a wheel fits each env."""
    wheels = [f for f in release_files if f["packagetype"] == "bdist_wheel" and not f.get("yanked")]
    if not wheels:
        return False
    for f in wheels[:1]:
        rp = f.get("requires_python") or ""
        if rp and not all(SpecifierSet(rp).contains(py + ".0") for py in pythons):
            return False
    return all(any(wheel_fits(f["filename"], env) for f in wheels) for env in envs)


def choose(name, specifiers, envs):
    """The newest final release of name that satisfies every specifier and fits every env it is needed on."""
    data = fetch(name)
    pythons = sorted({e[0] for e in envs})
    candidates = []
    for text, files in data["releases"].items():
        try:
            v = Version(text)
        except ValueError:
            continue
        if v.is_prerelease or v.is_devrelease or not files or all(f.get("yanked") for f in files):
            continue
        if all(SpecifierSet(s).contains(v) for s in specifiers):
            candidates.append((v, text, files))
    for v, text, files in sorted(candidates, reverse=True):
        if release_fits(files, pythons, envs):
            return text
    raise SystemExit("pin: no release of %s fits %s on %s" % (name, " ".join(specifiers) or "any", pythons))


def marker(envs):
    """A python_version marker that holds on exactly the Pythons of envs ("" when that is every one). Dependencies
    that differ by platform rather than Python are not expected; pin.py refuses them rather than guess."""
    pythons = sorted({e[0] for e in envs}, key=lambda p: int(p.split(".")[1]))
    for py in pythons:
        if {e for e in ENVS if e[0] == py} - set(envs):
            raise SystemExit("pin: a dependency is needed on some platforms of Python %s only; extend pin.py" % py)
    if len(pythons) == len(PYTHONS):
        return ""
    if pythons == list(PYTHONS[:len(pythons)]):
        return 'python_version < "%s"' % PYTHONS[len(pythons)]
    if pythons == list(PYTHONS[-len(pythons):]):
        return 'python_version >= "%s"' % pythons[0]
    return " or ".join('python_version == "%s"' % p for p in pythons)


def _macos(plat):
    """(major, minor) of a macosx_<major>_<minor>_<arch> tag, or None."""
    parts = plat.split("_")
    if len(parts) >= 4 and parts[1].isdigit() and parts[2].isdigit():
        return int(parts[1]), int(parts[2])
    return None


_LEGACY_MANYLINUX = {"manylinux1": (2, 5), "manylinux2010": (2, 12), "manylinux2014": (2, 17)}


def _glibc(plat):
    """(major, minor) of the glibc a manylinux tag needs, or None."""
    for legacy, v in _LEGACY_MANYLINUX.items():
        if plat.startswith(legacy + "_"):
            return v
    parts = plat.split("_")
    if parts[0] == "manylinux" and len(parts) >= 4 and parts[1].isdigit() and parts[2].isdigit():
        return int(parts[1]), int(parts[2])
    return None


def wheel_floor(filename, env):
    """The oldest OS the wheel installs on in env: (major, minor) of macOS on darwin, of glibc on linux; (0, 0) for a
    pure wheel. Assumes wheel_fits(filename, env)."""
    _, os_, machine = env
    best = None
    for plat in filename[:-len(".whl")].split("-")[-1].split("."):
        if plat == "any":
            return (0, 0)
        v = None
        if os_ == "darwin" and _macos_arch_fits(plat, machine):
            v = _macos(plat)
        elif os_ == "linux" and plat.endswith("_" + machine):
            v = _glibc(plat)
        if v is not None and (best is None or v < best):
            best = v
    return best or (0, 0)


def floors(closure):
    """{(os, machine): the oldest macOS / glibc every package of the closure has a wheel for}: per package the most
    lenient wheel pip could pick, then the strictest package, over every Python it is needed on."""
    out = {}
    for key, (_, version, envs) in closure.items():
        files = [f for f in fetch("%s/%s" % (key, version))["urls"]
                 if f["packagetype"] == "bdist_wheel" and not f.get("yanked")]
        for env in envs:
            fitting = [wheel_floor(f["filename"], env) for f in files if wheel_fits(f["filename"], env)]
            if not fitting:
                raise SystemExit("pin: %s %s has no wheel for %s" % (key, version, "/".join(env)))
            plat = env[1:]
            out[plat] = max(out.get(plat, (0, 0)), min(fitting))
    return out


def supported_text(fl):
    """The "Supported:" sentence of the header from floors(): e.g. macOS 15+ (arm64, x86_64), glibc 2.28+."""
    def version(v, os_):
        return ("%d" % v[0] if v[1] == 0 and v[0] >= 11 else "%d.%d" % v) if os_ == "darwin" else "%d.%d" % v

    parts = []
    for os_, label, lib in (("darwin", "macOS", ""), ("linux", "Linux", "glibc ")):
        groups = {}
        for (o, machine), v in sorted(fl.items()):
            if o == os_:
                groups.setdefault(v, []).append(machine)
        for v, machines in sorted(groups.items()):
            if os_ == "darwin":
                parts.append("macOS %s or later (%s)" % (version(v, os_), ", ".join(machines)))
            else:
                parts.append("Linux with %s%s or later (%s)" % (lib, version(v, os_), ", ".join(machines)))
    return "CPython 3.10-3.13 on " + " and ".join(parts) + "; not musl (Alpine) or Windows"


def requires(name, version):
    """The dependencies a release declares, as packaging Requirements."""
    info = fetch("%s/%s" % (name, version))["info"]
    return [Requirement(text) for text in info.get("requires_dist") or []]


def resolve():
    """{canonical name: (display name, version, envs)} for the whole closure of TOP.

    Each round walks the closure of the current pins, collecting for every dependency the environments it is needed in
    and every dependent's specifier, then chooses each unpinned dependency again against all of them. A choice that
    changed can change what it needs, so rounds repeat until nothing changes."""
    top = {canonicalize_name(n): v for n, v in TOP.items()}
    names = {canonicalize_name(n): n for n in TOP}
    pins = dict(top)
    for _ in range(20):  # settles in two or three rounds; the bound only stops a loop that never would
        needed = {n: set(ENVS) for n in top}
        specifiers = {n: ["==" + v] for n, v in top.items()}
        walked = {}
        queue = list(top)
        while queue:
            name = queue.pop(0)
            envs = needed[name]
            if walked.get(name) == envs:
                continue
            walked[name] = set(envs)
            if name not in pins:
                pins[name] = choose(name, specifiers.get(name, []), envs)
            for req in requires(name, pins[name]):
                dep = canonicalize_name(req.name)
                hit = {e for e in envs if req.marker is None or req.marker.evaluate(environment(e))}
                if not hit:
                    continue
                names.setdefault(dep, req.name)
                needed.setdefault(dep, set()).update(hit)
                spec = str(req.specifier)
                if spec and spec not in specifiers.setdefault(dep, []):
                    specifiers[dep].append(spec)
                queue.append(dep)
        changed = False
        for dep, envs in needed.items():
            if dep in top:
                for spec in specifiers[dep]:
                    if not SpecifierSet(spec).contains(Version(top[dep])):
                        raise SystemExit("pin: %s %s is outside what a dependent needs (%s)" % (dep, top[dep], spec))
                continue
            best = choose(dep, specifiers.get(dep, []), envs)
            if pins.get(dep) != best:
                pins[dep], changed = best, True
        for dep in [d for d in pins if d not in needed]:
            del pins[dep]
        if not changed:
            return {n: (names[n], pins[n], needed[n]) for n in pins}
    raise SystemExit("pin: the dependency closure did not settle")


HEADER = """\
# The engine's dependencies (src/rig2d), installed by the program on first start into its data directory with
#   pip install --require-hashes --only-binary=:all: --index-url https://pypi.org/simple --target <data>/cache/deps-...
# Every package, the transitive ones too, is pinned with the SHA-256 of every file of its release on PyPI, so the code
# that runs is fixed by this file. Pinned by hand: %s.
# Not livekit-agents: the engine vendors its avatar runner (src/rig2d/lkavatar.py).
%s
# Generated by tools/pin.py; do not edit by hand. To change a pin, edit TOP in tools/pin.py and run, from
# extensions/avatar2d/:  python3 tools/pin.py > requirements.txt
"""


def main():
    argparse.ArgumentParser(description=__doc__.split("\n\n")[0]).parse_args()
    closure = resolve()
    supported = textwrap.wrap("Supported (the oldest systems every pinned wheel installs on): %s."
                              % supported_text(floors(closure)), 116)
    out = [HEADER % (", ".join("%s==%s" % kv for kv in TOP.items()), "\n".join("# " + l for l in supported))]
    for key in sorted(closure):
        name, version, envs = closure[key]
        files = fetch("%s/%s" % (key, version))["urls"]
        hashes = sorted({f["digests"]["sha256"] for f in files})
        if not hashes:
            raise SystemExit("pin: %s %s has no files on PyPI" % (name, version))
        cond = marker(envs)
        line = "%s==%s" % (canonicalize_name(name), version) + (" ; " + cond if cond else "")
        out.append(line + " \\\n" + " \\\n".join("    --hash=sha256:" + h for h in hashes) + "\n")
    sys.stdout.write("".join(out))


if __name__ == "__main__":
    main()
