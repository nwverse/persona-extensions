"""The extension program: the extension protocol on stdin/stdout around the supervisor of the engine.

It answers the handshake with nothing installed (the standard library only); the engine's dependencies install in the
background (deps.py) while the bootstrap server answers /health (boot_http.py), then the supervisor runs the engine
(supervisor.py). Methods: manifest, initialize, ping, settings.check, ui.render, ui.action, mcp_tools.call.
"""
import json
import os
import signal
import sys
import tempfile

from . import config, deps, page, tools
from .supervisor import Supervisor
from .wire import Peer, RpcError

PROTOCOL = 1
# The package's root: the manifest and requirements.txt are there, this program in src/avatar2d/.
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
SRC = os.path.join(ROOT, "src")
SOURCE_ONLY = ("tags", "replaces", "icon")  # the catalog's, never in a runtime manifest (docs/reference.md)
# Only a test sets this: an installed extension gets a short allowlist of the hub's environment, and this is not on it.
# It names a stand-in engine script: the dependencies count as installed and that script runs instead of rig2d.service.
TEST_ENGINE = "AVATAR2D_TEST_ENGINE"


def first(*values):
    for v in values:
        if v:
            return v
    return ""


class Extension:
    def __init__(self, manifest, root=ROOT, make_deps=None, make_supervisor=None):
        self.manifest = {k: v for k, v in manifest.items() if k not in SOURCE_ONLY}
        self.root = root
        self.peer = None
        self.sup = None
        self.settings = config.Settings()
        self._make_deps = make_deps
        self._make_supervisor = make_supervisor

    # -- what page.py and tools.py read

    @property
    def engine(self):
        return self.sup.engine

    def status(self):
        return self.sup.status()

    def ready(self):
        return self.sup.ready()

    def retry(self):
        self.sup.retry()

    def invalidate(self):
        if self.peer is not None:
            self.peer.emit("ui.invalidate", {"contribution": page.ID})

    # -- the protocol

    def handle(self, method, params):
        if method == "manifest":
            return self.manifest
        if method == "initialize":
            return self.initialize(params)
        if self.sup is None:
            raise RpcError("initialize first", "not_initialized")
        if method == "ping":
            return {}
        if method == "settings.check":
            return self.settings_check(params)
        if method in ("ui.render", "ui.action"):
            if (params.get("contribution") or page.ID) != page.ID:
                raise RpcError("no contribution %s" % params.get("contribution"), "no_contribution")
            if method == "ui.render":
                return page.render(self, params)
            return page.action(self, params)
        if method == "mcp_tools.call":
            return tools.call(self, params)
        if method in ("mcp_tools.describe", "mcp_tools.do"):
            raise RpcError("avatar2d has no write tools", "no_contribution")
        raise RpcError("unknown method " + method, "unknown_method")

    def initialize(self, params):
        if params.get("protocol") != PROTOCOL:
            raise RpcError("this program speaks extension protocol %d" % PROTOCOL, "wrong_protocol")
        if self.sup is None:
            info = params.get("extension") or params.get("plugin") or {}
            info = info if isinstance(info, dict) else {}
            data_dir = first(info.get("data_dir"), os.environ.get("PERSONA_EXTENSION_DATA"),
                             os.environ.get("PERSONA_PLUGIN_DATA")) or tempfile.mkdtemp(prefix="avatar2d-")
            os.makedirs(data_dir, mode=0o700, exist_ok=True)
            socket_path = first(info.get("socket"), os.environ.get("PERSONA_EXTENSION_SOCKET"),
                                os.environ.get("PERSONA_PLUGIN_SOCKET"), os.path.join(data_dir, "avatar2d.sock"))
            settings_error = None
            try:
                self.settings = config.parse(params.get("config"))
            except config.ConfigError as e:
                settings_error = str(e)
            self.sup = self._supervisor(data_dir, socket_path, settings_error)
            self.sup.start()
        return {"protocol": PROTOCOL, "id": self.manifest["id"], "version": self.manifest["version"],
                "contributes": self.manifest.get("contributes", {})}

    def _supervisor(self, data_dir, socket_path, settings_error):
        test_engine = os.environ.get(TEST_ENGINE)
        if self._make_deps is not None:
            installer = self._make_deps(self.root, data_dir, self.invalidate)
        elif test_engine:
            installer = deps.Preinstalled()
        else:
            installer = deps.Installer(self.root, data_dir, on_change=self.invalidate)
        launcher = [sys.executable, test_engine] if test_engine else None
        make = self._make_supervisor or Supervisor
        return make(data_dir, socket_path, self.settings, installer, os.path.join(self.root, "src"),
                    launcher=launcher, on_change=self.invalidate, settings_error=settings_error)

    def settings_check(self, params):
        """{ok} or {ok: false, error}: the settings as they would be saved, checked before the hub saves them."""
        try:
            s = config.parse(params.get("config"))
        except config.ConfigError as e:
            return {"ok": False, "error": str(e)}
        if s.pack_path:
            problems = config.precheck_pack_dir(s.pack_path)
            if problems:
                return {"ok": False, "error": "本机角色包目录：" + problems[0]}
            problem = self.sup.check_pack(s.pack_path)
            if problem:
                return {"ok": False, "error": "本机角色包目录：" + problem}
        return {"ok": True}

    def close(self):
        if self.sup is not None:
            self.sup.stop()


def load_manifest(root=ROOT):
    name = "persona-extension.json" if os.path.exists(os.path.join(root, "persona-extension.json")) \
        else "persona-plugin.json"
    with open(os.path.join(root, name), encoding="utf-8") as f:
        return json.load(f)


def main():
    ext = Extension(load_manifest())
    stdin = open(sys.stdin.fileno(), encoding="utf-8", closefd=False)
    stdout = open(sys.stdout.fileno(), "w", encoding="utf-8", closefd=False)
    # stdout is the protocol: anything printed by mistake goes to the log instead.
    sys.stdout = sys.stderr

    def on_term(signum, frame):
        raise SystemExit(0)

    signal.signal(signal.SIGTERM, on_term)
    ext.peer = Peer(stdin, stdout, ext.handle)
    try:
        ext.peer.serve()
    except (SystemExit, KeyboardInterrupt):
        pass
    finally:
        # The hub closed stdin (or sent SIGTERM): stop the engine before the hub's own SIGTERM 5 s later.
        ext.close()
