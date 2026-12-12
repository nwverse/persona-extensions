"""The launcher as the hub runs it: a process on stdin/stdout that answers with nothing installed, runs the engine
(here the fake one) and stops it when stdin closes. Plus what the package may hold."""
import ast
import json
import os
import subprocess
import sys
import threading
import time
import unittest

import support

LAUNCHER = os.path.join(support.ROOT, "bin", "avatar2d")
# What the extension program may import: the standard library and itself (the engine, src/rig2d, has the dependencies).
STDLIB = {"ast", "collections", "concurrent", "errno", "hashlib", "http", "io", "json", "os", "platform", "re",
          "shutil", "signal", "socket", "socketserver", "stat", "subprocess", "sys", "tempfile", "threading", "time",
          "urllib"}


class Session:
    """The hub's side of the protocol over a launcher process."""

    def __init__(self, test, env):
        self.proc = subprocess.Popen([sys.executable, "-S", LAUNCHER], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     env=env, cwd=support.short_tempdir(test))
        self.answers, self.events = {}, []
        self.cv = threading.Condition()
        self.reader = threading.Thread(target=self._read, daemon=True)
        self.reader.start()
        test.addCleanup(self.kill)
        self.next = 0

    def _read(self):
        for line in self.proc.stdout:
            msg = json.loads(line)
            with self.cv:
                if "event" in msg:
                    self.events.append(msg)
                else:
                    self.answers[msg["id"]] = msg
                self.cv.notify_all()

    def send(self, method, params=None):
        self.next += 1
        key = self.next
        self.proc.stdin.write((json.dumps({"id": key, "method": method, "params": params or {}}) + "\n").encode())
        self.proc.stdin.flush()
        return key

    def ask(self, method, params=None, timeout=10):
        key = self.send(method, params)
        with self.cv:
            self.cv.wait_for(lambda: key in self.answers, timeout)
        return self.answers[key]

    def kill(self):
        if self.proc.poll() is None:
            self.proc.kill()
            self.proc.wait()
        for pipe in (self.proc.stdin, self.proc.stdout):
            try:
                pipe.close()
            except (OSError, ValueError):
                pass


class LauncherTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.record = os.path.join(self.tmp, "record.jsonl")
        env = {k: v for k, v in os.environ.items() if not k.startswith(("PERSONA_", "AVATAR2D_", "FAKE_ENGINE_"))}
        env.update(PERSONA_EXTENSION_SOCKET=os.path.join(self.tmp, "ext.sock"),
                   PERSONA_EXTENSION_DATA=os.path.join(self.tmp, "data"),
                   AVATAR2D_TEST_ENGINE=support.FAKE_ENGINE, FAKE_ENGINE_RECORD=self.record)
        self.env = env

    def test_handshake_engine_and_shutdown(self):
        s = Session(self, self.env)
        manifest = s.ask("manifest")["result"]
        self.assertEqual(manifest["id"], "avatar2d")
        self.assertEqual(s.ask("ping")["error"]["code"], "not_initialized")
        # initialize and an immediate call, without waiting for initialize's answer.
        init = s.send("initialize", {"protocol": 1, "hub": {"build": 202612120000, "locale": "zh-Hans"},
                                     "extension": {"id": "avatar2d", "version": manifest["version"]},
                                     "config": {"listen": "127.0.0.1:18793", "max_sessions": 2, "quality": "720",
                                                "pack_path": ""}, "secrets": {}})
        self.assertEqual(s.ask("ping"), {"id": init + 1, "result": {}})
        self.assertEqual(s.answers[init]["result"]["id"], "avatar2d")
        self.assertTrue(support.wait_until(lambda: any(r["event"] == "start" for r in support.read_records(
            self.record)), 10))
        start = support.read_records(self.record)[0]
        self.assertEqual(start["argv"][start["argv"].index("--quality") + 1], "720")
        self.assertEqual(start["argv"][start["argv"].index("--data-dir") + 1], os.path.join(self.tmp, "data"))

        def ready():
            text = s.ask("mcp_tools.call", {"contribution": "avatar2d_status"})["result"]["text"]
            return json.loads(text)["extension"]["state"] == "ready"

        self.assertTrue(support.wait_until(ready, 10))
        self.assertTrue(any(e["event"] == "ui.invalidate" for e in s.events))
        view = s.ask("ui.render", {"contribution": "packs", "state": "", "placement": "extension_page",
                                   "size": "full", "ui_version": 3})["result"]
        self.assertEqual(view["title"], "2D 数字人")
        self.assertEqual(s.ask("settings.check", {"config": {"listen": "8.8.8.8:18790"}, "secrets": {}})
                         ["result"]["ok"], False)
        # The hub closes stdin: the program stops the engine and exits well within the hub's 5 seconds.
        t = time.monotonic()
        s.proc.stdin.close()
        self.assertEqual(s.proc.wait(6), 0)
        self.assertLess(time.monotonic() - t, 5.0)
        self.assertIn({"event": "term"}, support.read_records(self.record))
        self.assertFalse(os.path.exists(os.path.join(self.tmp, "ext.sock")))

    def test_a_pipelined_first_call_never_reports_ready_without_an_engine(self):
        # initialize and three calls in one write: they are answered while the engine is still being started, and
        # every answer must agree (no "ready" status next to "cannot reach the engine").
        s = Session(self, self.env)
        lines = [{"id": 1, "method": "initialize", "params": {"protocol": 1, "config": {"listen": "127.0.0.1:18794"}}},
                 {"id": 2, "method": "mcp_tools.call", "params": {"contribution": "avatar2d_status"}},
                 {"id": 3, "method": "mcp_tools.call", "params": {"contribution": "avatar2d_packs"}},
                 {"id": 4, "method": "ui.render", "params": {"contribution": "packs", "state": "",
                                                             "placement": "extension_page", "ui_version": 3}}]
        s.proc.stdin.write("".join(json.dumps(m) + "\n" for m in lines).encode())
        s.proc.stdin.flush()
        with s.cv:
            self.assertTrue(s.cv.wait_for(lambda: all(k in s.answers for k in (1, 2, 3, 4)), 10))
        status = json.loads(s.answers[2]["result"]["text"])
        state = status["extension"]["state"]
        self.assertIn(state, ("starting", "ready"))
        if state == "ready":
            self.assertIn("engine", status)
            self.assertIn("result", s.answers[3])
        else:
            self.assertEqual(s.answers[3]["error"]["code"], "not_ready")
            self.assertIn("state starting", s.answers[3]["error"]["message"])
        view = s.answers[4]["result"]
        engine = view["sections"][0]["items"][0]
        self.assertIn(engine["value"], ("正在启动", "运行中"))
        self.assertNotIn("读不到", json.dumps(view, ensure_ascii=False))

    def test_sigterm_also_stops_the_engine(self):
        s = Session(self, self.env)
        s.ask("initialize", {"protocol": 1, "config": {}})
        self.assertTrue(support.wait_until(lambda: support.read_records(self.record), 10))
        time.sleep(0.5)
        s.proc.terminate()
        s.proc.wait(6)
        self.assertTrue(support.wait_until(lambda: {"event": "term"} in support.read_records(self.record), 5))


class PackageTest(unittest.TestCase):
    def test_the_program_imports_only_the_standard_library(self):
        src = os.path.join(support.SRC, "avatar2d")
        for name in sorted(os.listdir(src)):
            if not name.endswith(".py"):
                continue
            with open(os.path.join(src, name), encoding="utf-8") as f:
                tree = ast.parse(f.read(), name)
            for node in ast.walk(tree):
                if isinstance(node, ast.Import):
                    mods = [a.name for a in node.names]
                elif isinstance(node, ast.ImportFrom):
                    if node.level:
                        continue  # the program's own modules
                    mods = [node.module]
                else:
                    continue
                for mod in mods:
                    self.assertIn(mod.split(".")[0], STDLIB, "%s imports %s" % (name, mod))

    def test_no_pictures_but_the_icon(self):
        """Characters are private: the package carries code and the icon, never a pack or a test picture."""
        found = []
        for top in ("bin", "src", "assets"):
            for dirpath, _, files in os.walk(os.path.join(support.ROOT, top)):
                for f in files:
                    if f.lower().endswith((".png", ".jpg", ".jpeg", ".webp", ".gif", ".zip")):
                        found.append(os.path.relpath(os.path.join(dirpath, f), support.ROOT))
        self.assertEqual(found, ["assets/icon.png"])

    def test_engine_copy(self):
        """src/rig2d is tools/sync_extension.sh's copy of the engine: its modules and the vendored code's license."""
        engine = os.path.join(support.SRC, "rig2d")
        names = set(os.listdir(engine)) - {"__pycache__"}
        self.assertIn("service.py", names)
        self.assertNotIn("bench.py", names)
        self.assertTrue(all(n.endswith(".py") or n == "LICENSE.livekit-agents" for n in names), names)
        if "lkavatar.py" in names:
            self.assertIn("LICENSE.livekit-agents", names)


if __name__ == "__main__":
    unittest.main()
