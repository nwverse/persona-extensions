"""The engine's dependencies: a Python that can run it and requirements.txt installed into the data directory.

The package carries only source. On first start, a background thread picks an interpreter (this one when it is 3.10 to
3.13, else the first python3.13 … python3.10 on PATH), then runs

    <python> -m pip install --require-hashes --only-binary=:all: --index-url https://pypi.org/simple
                            --target <data>/cache/deps-py3XX-<digest> -r requirements.txt

where <digest> is the start of requirements.txt's SHA-256: every package, the transitive ones too, is pinned with the
hashes of its files, so what runs is fixed by that file. The install builds into a temporary directory and renames it
into place, so a directory with the final name is always complete; directories of other digests or Pythons are then
removed. Progress (packages collected, the phase) is kept for /health and the page.

Some pinned wheels need a recent system (requirements.txt's header, written by tools/pin.py): pip on an older macOS or
glibc, or on musl, finds no file it may install and says "No matching distribution found". Without a network error in
the same output that means this hub is not supported, and the page says so instead of blaming the network.
"""
import hashlib
import os
import platform
import re
import shutil
import subprocess
import sys
import threading
import time

PYPI_INDEX = "https://pypi.org/simple"
SUPPORTED = ((3, 10), (3, 14))  # [lowest, first refused): numpy 2.2 (the last for 3.10) has no 3.14 wheels
CANDIDATES = ("python3.13", "python3.12", "python3.11", "python3.10")
PIP_SECONDS = 30 * 60
PROBE_SECONDS = 20
FREE_BYTES_LEAST = 600 * 1024 * 1024  # the install is about 130 MB; pip's download cache and wheels need room too
RETRY_FIRST, RETRY_MOST = 60, 30 * 60
# The oldest systems every wheel in requirements.txt installs on (its "Supported" header line; a test keeps them equal).
MACOS_LEAST, GLIBC_LEAST = "15", "2.28"
PLATFORMS_TEXT = ("macOS %s 或更新（Apple 芯片或 Intel），或 glibc %s 及以上的 Linux（x86_64 或 aarch64）"
                  % (MACOS_LEAST, GLIBC_LEAST))
_NO_MATCH = re.compile(r"No matching distribution found for ([A-Za-z0-9][A-Za-z0-9_.\-]*)")
# pip's words when it could not reach the index: then "No matching distribution" is about the network, not the platform.
_NETWORK = re.compile(r"Retrying \(Retry\(|NewConnectionError|ConnectTimeout|ReadTimeout|ConnectionError|ProxyError|"
                      r"SSLError|Could not fetch URL|Max retries exceeded|Name or service not known|"
                      r"nodename nor servname|Temporary failure in name resolution|Network is unreachable|"
                      r"Connection refused|timed out", re.I)
_CREDENTIALS = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]+@")
_MARKER = re.compile(r'python_version\s*(<=|>=|==|!=|<|>)\s*"(\d+)\.(\d+)"')


def version_text(v):
    return "%d.%d" % (v[0], v[1])


def supported(v):
    return SUPPORTED[0] <= tuple(v[:2]) < SUPPORTED[1]


def scrub(line, limit=200):
    """A pip output line fit for the page and the log: no credentials in URLs (a proxy's), bounded."""
    line = _CREDENTIALS.sub(r"\1***@", line.strip())
    return line if len(line) <= limit else line[:limit - 1] + "…"


def this_system(system=platform.system, machine=platform.machine, mac_ver=platform.mac_ver,
                libc_ver=platform.libc_ver):
    """This machine as the unsupported-platform message names it: "macOS 14.6 arm64", "Linux glibc 2.27 x86_64"."""
    arch = machine() or "?"
    name = system()
    if name == "Darwin":
        return "macOS %s %s" % (mac_ver()[0] or "?", arch)
    if name == "Linux":
        lib, version = libc_ver()
        if lib == "glibc" and version:
            return "Linux glibc %s %s" % (version, arch)
        return "Linux（不是 glibc，可能是 musl）%s" % arch
    return "%s %s" % (name or "?", arch)


def expected_packages(requirements, version):
    """How many packages requirements.txt installs on this Python (its python_version markers evaluated): the
    denominator of the progress. Only the marker forms tools/pin.py writes are understood; others count as needed."""
    names = 0
    for raw in requirements.splitlines():
        line = raw.strip()
        if not line or line.startswith(("#", "-")):
            continue
        spec, _, marker = line.rstrip("\\").partition(";")
        if not spec.strip():
            continue
        if marker.strip() and not _marker_holds(marker, version):
            continue
        names += 1
    return names


def _marker_holds(marker, version):
    have = tuple(version[:2])
    results = []
    for part in re.split(r"\s+or\s+", marker.strip()):
        ok = True
        for clause in re.split(r"\s+and\s+", part.strip()):
            m = _MARKER.fullmatch(clause.strip())
            if not m:
                return True  # not understood: count it, the number is only a progress hint
            op, want = m.group(1), (int(m.group(2)), int(m.group(3)))
            ok = ok and {"<": have < want, "<=": have <= want, ">": have > want, ">=": have >= want,
                         "==": have == want, "!=": have != want}[op]
        results.append(ok)
    return any(results)


def probe(python, run=subprocess.run):
    """(major, minor) of the interpreter at python, or None when it does not start."""
    try:
        done = run([python, "-I", "-c", "import sys; print('%d %d' % sys.version_info[:2])"],
                   stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=PROBE_SECONDS)
    except (OSError, subprocess.SubprocessError):
        return None
    try:
        major, minor = done.stdout.decode().split()
        return int(major), int(minor)
    except (ValueError, AttributeError):
        return None


def choose_python(current=None, which=shutil.which, run=subprocess.run):
    """(path, (major, minor)) of the interpreter for the engine, or (None, this one's version) when none fits."""
    current = current or (sys.executable, tuple(sys.version_info[:2]))
    if current[0] and supported(current[1]):
        return current
    for name in CANDIDATES:
        path = which(name)
        if not path:
            continue
        v = probe(path, run)
        if v and supported(v):
            return path, v
    return None, current[1]


class Installer:
    """Installs requirements.txt for the engine in a thread of its own; status() says how far it got."""

    def __init__(self, root, data_dir, on_change=None, popen=subprocess.Popen, run=subprocess.run,
                 python=None, which=shutil.which, disk_usage=shutil.disk_usage):
        self.requirements = os.path.join(root, "requirements.txt")
        self.data_dir = data_dir
        self.cache = os.path.join(data_dir, "cache")
        self._on_change = on_change or (lambda: None)
        self._popen, self._run, self._which, self._disk_usage = popen, run, which, disk_usage
        self._python_hint = python
        self._lock = threading.Lock()
        self._wake = threading.Event()
        self._stop = threading.Event()
        self._ready = threading.Event()
        self._proc = None
        self._thread = None
        self._retry_in = RETRY_FIRST
        self.python = None
        self.version = None
        self.path = None
        self._status = {"state": "installing", "message": "正在准备运行环境……", "phase": "checking"}

    # -- what others read

    def status(self):
        """The install's state for /health and the page (without the internal "retry" flag)."""
        with self._lock:
            out = dict(self._status)
        out.pop("retry", None)
        return out

    def ready(self):
        return self._ready.is_set()

    def wait(self, timeout=None):
        """True once the dependencies are in place (False on timeout or when stopped first)."""
        end = None if timeout is None else time.monotonic() + timeout
        while not self._ready.is_set():
            if self._stop.is_set():
                return False
            left = None if end is None else end - time.monotonic()
            if left is not None and left <= 0:
                return False
            self._ready.wait(0.2 if left is None else min(0.2, left))
        return True

    # -- control

    def start(self):
        self._thread = threading.Thread(target=self._main, name="avatar2d-deps", daemon=True)
        self._thread.start()

    def retry(self):
        """Try again now instead of after the backoff (the page's 重试 button)."""
        self._retry_in = RETRY_FIRST
        self._wake.set()

    def stop(self):
        self._stop.set()
        self._wake.set()
        with self._lock:
            proc = self._proc
        if proc is not None and proc.poll() is None:
            try:
                proc.kill()
            except OSError:
                pass

    # -- the thread

    def _set(self, **status):
        with self._lock:
            self._status = status
        self._on_change()

    def _main(self):
        while not self._stop.is_set():
            try:
                if self._attempt():
                    return
            except Exception as e:  # noqa: BLE001  a bug here must leave a status, not a dead thread
                self._set(state="error", phase="failed", message="安装依赖时出错（%s）。" % type(e).__name__)
            if self._stop.is_set():
                return
            wait = self._retry_in
            self._retry_in = min(self._retry_in * 2, RETRY_MOST)
            with self._lock:
                status = dict(self._status)
            if status.get("retry", True):
                status["message"] = status.get("message", "") + " %d 秒后自动重试，也可以在页面上点「重试」。" % wait
                self._set(**status)
            self._wake.wait(wait if status.get("retry", True) else None)
            self._wake.clear()

    def _attempt(self):
        """True when the dependencies are ready; False after setting an error status."""
        self._set(state="installing", phase="checking", message="正在检查 Python……")
        python, version = self._python_hint or choose_python(which=self._which, run=self._run)
        self.python, self.version = python, version
        if python is None:
            self._set(state="error", phase="python", retry=False, python=version_text(version),
                      message="需要 Python 3.10 到 3.13，hub 上的 python3 是 %s，PATH 里也没有 python3.10–3.13。"
                              "装一个（比如 Homebrew 的 python@3.12，或系统包 python3.12）后在扩展设置里重启这个扩展。"
                              % version_text(version))
            return False
        with open(self.requirements, "rb") as f:
            body = f.read()
        digest = hashlib.sha256(body).hexdigest()[:12]
        target = os.path.join(self.cache, "deps-py%d%d-%s" % (version[0], version[1], digest))
        if os.path.isdir(target):
            self._done(target)
            return True
        os.makedirs(self.cache, mode=0o700, exist_ok=True)
        try:
            free = self._disk_usage(self.cache).free
        except OSError:
            free = FREE_BYTES_LEAST
        if free < FREE_BYTES_LEAST:
            self._set(state="error", phase="disk", python=version_text(version),
                      message="hub 这台机器的磁盘只剩 %d MB，装不下数字人引擎的依赖（约 130 MB，安装时要 600 MB）。"
                              "清出空间后在页面上点「重试」。" % (free // (1024 * 1024)))
            return False
        try:
            pip = self._run([python, "-m", "pip", "--version"], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL, timeout=PROBE_SECONDS * 3, env=self._env())
            has_pip = pip.returncode == 0
        except (OSError, subprocess.SubprocessError):
            has_pip = False
        if not has_pip:
            self._set(state="error", phase="pip", retry=False, python=version_text(version),
                      message="这个 Python（%s）没有 pip。Debian/Ubuntu 上装 python3-pip（或对应版本的 venv/pip 包）"
                              "后重启这个扩展。" % version_text(version))
            return False
        return self._install(python, version, body, target)

    def _env(self):
        # PyPI itself whatever the machine's pip configuration says: the manifest's network list has only PyPI's
        # hosts, so a mirror from a config file or PIP_* variable would be refused in a sandbox anyway.
        env = {k: v for k, v in os.environ.items() if not k.startswith("PIP_")}
        env.update(PIP_CONFIG_FILE=os.devnull, PIP_DISABLE_PIP_VERSION_CHECK="1", PIP_NO_INPUT="1",
                   PYTHONNOUSERSITE="1")
        return env

    def _install(self, python, version, body, target):
        total = expected_packages(body.decode("utf-8", "replace"), version)
        building = target + ".new"
        shutil.rmtree(building, ignore_errors=True)
        pip_cache = os.path.join(self.cache, "pip")
        argv = [python, "-m", "pip", "install", "--disable-pip-version-check", "--no-input", "--progress-bar", "off",
                "--index-url", PYPI_INDEX, "--require-hashes", "--only-binary=:all:", "--cache-dir", pip_cache,
                "--target", building, "-r", self.requirements]
        done, phase, tail = 0, "downloading", []
        no_match, network = None, False
        self._set(state="installing", phase=phase, done=0, total=total, python=version_text(version),
                  message="正在安装数字人引擎的依赖（约 130 MB）：0/%d。" % total)
        started = time.monotonic()
        try:
            proc = self._popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                               env=self._env(), cwd=self.cache)
        except OSError as e:
            self._set(state="error", phase="failed", python=version_text(version),
                      message="启动 pip 失败（%s）。" % type(e).__name__)
            return False
        with self._lock:
            self._proc = proc
        timer = threading.Timer(PIP_SECONDS, proc.kill)
        timer.daemon = True
        timer.start()
        try:
            for raw in proc.stdout:
                line = raw.decode("utf-8", "replace").rstrip()
                if not line:
                    continue
                tail = (tail + [line])[-5:]
                network = network or bool(_NETWORK.search(line))
                m = _NO_MATCH.search(line)
                if m and no_match is None:
                    no_match = m.group(1)
                if line.startswith("Collecting "):
                    done += 1
                elif line.startswith("Installing collected packages"):
                    phase = "installing"
                else:
                    continue
                self._set(state="installing", phase=phase, done=done, total=max(total, done),
                          python=version_text(version),
                          message=("正在安装数字人引擎的依赖（约 130 MB）：%d/%d。" % (done, max(total, done)))
                          if phase == "downloading" else "正在把依赖装进数据目录……")
            code = proc.wait()
        finally:
            timer.cancel()
            with self._lock:
                self._proc = None
        if self._stop.is_set():
            shutil.rmtree(building, ignore_errors=True)
            return False
        if code != 0 and no_match and not network:
            # The index answered but has no file of that pin for this system: retrying cannot help.
            shutil.rmtree(building, ignore_errors=True)
            self._set(state="error", phase="platform", retry=False, python=version_text(version),
                      message="这台 hub 的系统或 CPU 不受支持：pip 找不到能装在这里的 %s（这台是 %s）。"
                              "数字人引擎需要 %s。" % (scrub(no_match, 80), this_system(), PLATFORMS_TEXT))
            return False
        if code != 0:
            shutil.rmtree(building, ignore_errors=True)
            last = next((scrub(l) for l in reversed(tail) if l.strip()), "没有输出")
            took = time.monotonic() - started
            why = "超过 %d 分钟没装完" % (PIP_SECONDS // 60) if took >= PIP_SECONDS else last
            self._set(state="error", phase="failed", python=version_text(version),
                      message="pip 没装上依赖（%s）。要能访问 pypi.org 和 files.pythonhosted.org。" % why)
            return False
        os.rename(building, target)
        shutil.rmtree(pip_cache, ignore_errors=True)  # rebuildable; the installed tree is what runs
        self._done(target)
        return True

    def _done(self, target):
        keep = os.path.basename(target)
        try:
            names = os.listdir(self.cache)
        except OSError:
            names = []
        for name in names:
            if name.startswith("deps-") and name != keep:
                shutil.rmtree(os.path.join(self.cache, name), ignore_errors=True)
        self.path = target
        self._ready.set()
        self._set(state="ready", phase="ready", python=version_text(self.version), message="依赖已就绪。")


class Preinstalled:
    """Dependencies that are already in place (tests, or an engine that needs none): ready at once."""

    def __init__(self, python=None, path="", version=None):
        self.python = python or sys.executable
        self.version = tuple(version or sys.version_info[:2])
        self.path = path
        self._ready = threading.Event()
        self._ready.set()

    def status(self):
        return {"state": "ready", "phase": "ready", "python": version_text(self.version), "message": "依赖已就绪。"}

    def ready(self):
        return True

    def wait(self, timeout=None):
        return True

    def start(self):
        pass

    def retry(self):
        pass

    def stop(self):
        pass
