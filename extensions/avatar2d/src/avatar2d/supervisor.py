"""Runs the engine (rig2d.service) as a child process and keeps it running.

While the dependencies install, the bootstrap server (boot_http) answers on the extension's socket. Once they are in
place the supervisor hands the socket over: it closes the bootstrap server, removes the socket file and starts

    <python> -m rig2d.service --data-dir DATA --listen 127.0.0.1:PORT --mgmt-socket SOCK --max-sessions N
                              --quality Q --logdir DATA/logs [--pack-path PATH]

with PYTHONPATH = <deps dir>:<package src>; the engine binds the socket for its management API and the loopback port
for the contract service. When the engine exits (or stops answering /health) the bootstrap server takes the socket back
and the engine is started again after a backoff (1 s doubling to 60 s; a run of a minute counts as recovered). Before
each start the loopback address of the contract service is tried, so a port held by another program is reported in plain
words (and retried on the same backoff) instead of as a bare exit code. stop() ends everything within STOP_SECONDS: the
engine gets SIGTERM, then SIGKILL.

The engine's stdout and stderr go to this program's stderr (the hub's log); never to stdout, which is the protocol.
"""
import errno
import json
import os
import signal
import socket
import subprocess
import threading
import time

from . import boot_http
from .client import Engine, EngineError

READY_SECONDS = 120        # from spawn to a ready /health: imports, pack load, the quality self-test
HEALTH_EVERY = 15          # once ready, how often /health is probed
HEALTH_FAILS = 3           # this many failed probes in a row restart the engine
BACKOFF_FIRST, BACKOFF_MOST = 1.0, 60.0
RECOVERED_SECONDS = 60
TERM_SECONDS = 3.0         # SIGTERM to SIGKILL
STOP_SECONDS = 4.5         # the whole stop: the hub sends SIGTERM 5 s after closing stdin
CHECK_SECONDS = 8          # the engine's pack check in settings.check (the hub waits 10 s)
STARTING = "数字人引擎正在启动……"

# Validates a pack directory with the engine's own loader, read-only, and explains a failure in plain words.
_CHECK_PACK = r"""
import json, sys
path = sys.argv[1]
try:
    from rig2d.pack import load_pack
except Exception as e:
    print(json.dumps({"ok": True, "skipped": type(e).__name__}))
    raise SystemExit(0)
try:
    load_pack(path)
    out = {"ok": True}
except Exception as e:
    try:
        from rig2d.messages import explain
        message = explain(e, kind="pack", scrub=[path])["message"]
    except Exception:
        message = str(e).replace(path, "<目录>")
    out = {"ok": False, "error": message}
print(json.dumps(out, ensure_ascii=False))
"""


class Supervisor:
    def __init__(self, data_dir, socket_path, settings, deps, src_dir, launcher=None, on_change=None,
                 settings_error=None, popen=subprocess.Popen):
        self.data_dir = data_dir
        self.socket_path = socket_path
        self.settings = settings
        self.deps = deps
        self.src_dir = src_dir
        self.launcher = launcher
        self.settings_error = settings_error
        self._on_change = on_change or (lambda: None)
        self._popen = popen
        self.boot = boot_http.BootServer(socket_path, self.status)
        self.engine = Engine(socket_path)
        self._lock = threading.Lock()
        self._stop = threading.Event()
        self._thread = None
        self._proc = None
        self._state = None  # None while the dependencies decide; then starting / ready / error / stopped
        self._message = ""
        self._phase = None  # what an error is about: "engine" (it exited or hung) or "port" (the address is taken)
        self.restarts = 0
        self.last_exit = None

    # -- what the engine is started with

    def command(self):
        s = self.settings
        argv = list(self.launcher) if self.launcher else [self.deps.python, "-m", "rig2d.service"]
        argv += ["--data-dir", self.data_dir, "--listen", s.listen, "--mgmt-socket", self.socket_path,
                 "--max-sessions", str(s.max_sessions), "--quality", s.quality,
                 "--logdir", os.path.join(self.data_dir, "logs")]
        if s.pack_path:
            argv += ["--pack-path", s.pack_path]
        return argv

    def environment(self):
        env = dict(os.environ)
        env["PYTHONPATH"] = os.pathsep.join(p for p in (self.deps.path, self.src_dir) if p)
        env["PYTHONNOUSERSITE"] = "1"         # only what requirements.txt pinned, never the user's site-packages
        env["PYTHONDONTWRITEBYTECODE"] = "1"  # the package directory is read-only in a sandbox
        env.pop("PYTHONHOME", None)
        return env

    # -- status

    def status(self):
        """The extension's state for /health, the page and the tools: installing / starting / ready / error / stopped,
        with a plain message, the install's progress, the Python in use and the engine's restarts."""
        if self.settings_error:
            return {"state": "error", "phase": "settings", "message": self.settings_error}
        with self._lock:
            state, message, phase = self._state, self._message, self._phase
        if state is None:
            out = self.deps.status()
            if out.get("state") == "ready":
                # The dependencies are in place but the supervising thread has not started the engine yet (it is
                # between deps.wait() and the spawn): "ready" belongs to a running engine only.
                state, message, out = "starting", STARTING, None
        if state is not None:
            out = {"state": state, "message": message}
            if phase:
                out["phase"] = phase
            v = getattr(self.deps, "version", None)
            if v:
                out["python"] = "%d.%d" % tuple(v[:2])
        if self.restarts:
            out["restarts"] = self.restarts
        if self.last_exit is not None:
            out["last_exit"] = self.last_exit
        return out

    def ready(self):
        with self._lock:
            return self._state == "ready"

    def _set(self, state, message, phase=None):
        with self._lock:
            changed = (state, message, phase) != (self._state, self._message, self._phase)
            self._state, self._message, self._phase = state, message, phase
        if changed:
            self._on_change()

    # -- control

    def start(self):
        """Starts the dependency install and the supervising thread; returns at once."""
        self.deps.start()
        self._thread = threading.Thread(target=self._main, name="avatar2d-supervisor", daemon=True)
        self._thread.start()

    def retry(self):
        """The page's 重试: install the dependencies again now."""
        self.deps.retry()

    def stop(self):
        """Stops the engine, the install and the bootstrap server, within STOP_SECONDS."""
        end = time.monotonic() + STOP_SECONDS
        self._stop.set()
        self.deps.stop()
        with self._lock:
            proc = self._proc
        if proc is not None:
            _terminate(proc, min(TERM_SECONDS, max(0.5, end - time.monotonic() - 1.0)))
        if self._thread is not None:
            self._thread.join(max(0.1, end - time.monotonic() - 0.3))
        self.boot.stop()
        boot_http.unlink_socket(self.socket_path)  # the engine's, left behind when it was stopped
        with self._lock:
            self._state, self._message, self._phase = "stopped", "已停止。", None

    # -- the supervising thread

    def _serve_boot(self):
        try:
            self.boot.start()
        except OSError as e:
            # The hub could not reach this extension's HTTP, but the engine can still be started (it binds anew).
            self._set("error", "扩展的本机 HTTP 套接字开不了（%s）。" % type(e).__name__)

    def _main(self):
        try:
            self._supervise()
        except Exception as e:  # noqa: BLE001  a bug here must leave a reason on the page, not a dead thread
            self._set("error", "监管数字人引擎时出错（%s），重启这个扩展试试。" % type(e).__name__)

    def _supervise(self):
        self._serve_boot()
        if self.settings_error:
            return
        if not self.deps.wait():
            return
        self._set("starting", STARTING)
        backoff = BACKOFF_FIRST
        os.makedirs(os.path.join(self.data_dir, "logs"), mode=0o700, exist_ok=True)
        while not self._stop.is_set():
            started = time.monotonic()
            busy = self.port_problem()
            if busy:
                # Not worth a spawn: the engine would only exit with a bind error the owner never sees. The bootstrap
                # server keeps the socket and the address is tried again on the backoff.
                self._set("error", "%s%d 秒后再试。" % (busy, int(backoff)), "port")
                if self._stop.wait(backoff):
                    return
                backoff = min(backoff * 2, BACKOFF_MOST)
                continue
            self._set("starting", STARTING)
            self.boot.stop()
            boot_http.unlink_socket(self.socket_path)
            try:
                proc = self._popen(self.command(), stdin=subprocess.DEVNULL, stdout=2, env=self.environment(),
                                   cwd=self.src_dir)
            except OSError as e:
                proc, why = None, "启动数字人引擎失败（%s）" % type(e).__name__
            else:
                with self._lock:
                    self._proc = proc
                why = self._watch(proc)
                with self._lock:
                    self._proc = None
            if self._stop.is_set():
                return
            if time.monotonic() - started >= RECOVERED_SECONDS:
                backoff = BACKOFF_FIRST
            self.restarts += 1
            if proc is not None:
                self.last_exit = proc.returncode
            self._serve_boot()
            # An engine that exits with an error right after the probe can have lost the address to another program
            # in between: its bind error is in the hub's log only, so say it here.
            busy = self.port_problem() if proc is not None and proc.returncode not in (0, None) else None
            if busy:
                self._set("error", "%s%d 秒后再试。" % (busy, int(backoff)), "port")
            else:
                self._set("error", "%s，%d 秒后重启。" % (why, int(backoff)), "engine")
            if self._stop.wait(backoff):
                return
            backoff = min(backoff * 2, BACKOFF_MOST)

    def port_problem(self):
        """An owner-facing sentence when the contract service's address cannot be bound now, else None.

        The address is bound once and closed at once, the way the engine's server binds it (SO_REUSEADDR, as asyncio
        does on POSIX): a port in TIME_WAIT after the previous engine is no conflict, a port another program listens
        on is."""
        listen = self.settings.listen
        host, _, port = listen.rpartition(":")
        try:
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        except OSError:
            return None  # cannot even ask: let the engine try
        try:
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            s.bind((host, int(port)))
        except OSError as e:
            if e.errno == errno.EADDRINUSE:
                return "服务地址 %s 已被别的程序占用：在设置里换一个端口，或关掉占用它的程序。" % listen
            if e.errno == errno.EACCES:
                return "这台机器不让数字人引擎用服务地址 %s（没有权限）：在设置里换一个端口。" % listen
            return "服务地址 %s 用不了（%s）：在设置里换一个端口。" % (listen, errno.errorcode.get(e.errno, e.errno))
        except ValueError:
            return None  # config.parse_listen keeps this from happening
        finally:
            s.close()
        return None

    def _watch(self, proc):
        """Waits for the engine to answer /health, then keeps probing it; returns why it ended (owner-facing)."""
        deadline = time.monotonic() + READY_SECONDS
        ready, fails, next_probe = False, 0, time.monotonic()
        while True:
            code = proc.poll()
            if code is not None:
                return "数字人引擎退出了（退出码 %s）" % code
            if self._stop.is_set():
                _terminate(proc, TERM_SECONDS)  # stop() may have looked before this engine was there
                return "已停止"
            now = time.monotonic()
            if now >= next_probe:
                ok = self._healthy()
                if not ready:
                    if ok:
                        ready = True
                        self._set("ready", "运行中。")
                        next_probe = now + HEALTH_EVERY
                    elif now >= deadline:
                        _terminate(proc, TERM_SECONDS)
                        return "数字人引擎 %d 秒内没有准备好" % READY_SECONDS
                    else:
                        next_probe = now + 0.5
                else:
                    fails = 0 if ok else fails + 1
                    if fails >= HEALTH_FAILS:
                        _terminate(proc, TERM_SECONDS)
                        return "数字人引擎连续 %d 次没有应答" % HEALTH_FAILS
                    next_probe = now + HEALTH_EVERY
            self._stop.wait(0.1)

    def _healthy(self):
        try:
            doc = self.engine.health(timeout=5)
        except EngineError:
            return False
        return isinstance(doc, dict) and doc.get("state", "ready") == "ready"

    # -- settings.check's second opinion

    def check_pack(self, path):
        """The engine's own check of a local pack directory: None when it passes or cannot run (the dependencies are not
        installed yet, or it took too long: the engine reports a bad pack when it loads it), else the problem."""
        if not self.deps.ready() or self.launcher:
            return None
        try:
            done = subprocess.run([self.deps.python, "-c", _CHECK_PACK, path], stdin=subprocess.DEVNULL,
                                  stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, env=self.environment(),
                                  cwd=self.src_dir, timeout=CHECK_SECONDS)
            doc = json.loads(done.stdout.decode("utf-8").strip().splitlines()[-1])
        except (OSError, subprocess.SubprocessError, ValueError, IndexError):
            return None
        return None if doc.get("ok") else str(doc.get("error") or "角色包没有通过检查。")


def _terminate(proc, grace):
    """SIGTERM, then SIGKILL after grace seconds; waits briefly for the exit."""
    if proc.poll() is not None:
        return
    try:
        proc.send_signal(signal.SIGTERM)
    except OSError:
        return
    try:
        proc.wait(grace)
        return
    except subprocess.TimeoutExpired:
        pass
    try:
        proc.kill()
        proc.wait(1.0)
    except (OSError, subprocess.TimeoutExpired):
        pass
