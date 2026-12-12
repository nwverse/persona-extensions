"""The read-only assistant tools against a fake management API (tests/fake_engine.py on a unix socket)."""
import json
import os
import subprocess
import sys
import unittest

import support
from avatar2d import client, config, tools
from avatar2d.wire import RpcError


class FakeExt:
    """What tools.py and page.py read of the extension: the supervisor's status and the engine client."""

    def __init__(self, sock, state="ready", status=None):
        self.engine = client.Engine(sock)
        self.settings = config.Settings()
        self.state = state
        self._status = status or {"state": state, "message": "运行中。"}
        self.retried = 0

    def status(self):
        return dict(self._status)

    def ready(self):
        return self.state == "ready"

    def retry(self):
        self.retried += 1


def start_fake_engine(test, pack_path=""):
    tmp = support.short_tempdir(test)
    sock = os.path.join(tmp, "engine.sock")
    argv = [sys.executable, support.FAKE_ENGINE, "--data-dir", tmp, "--listen", "127.0.0.1:18792", "--mgmt-socket",
            sock, "--max-sessions", "4", "--quality", "auto", "--logdir", tmp]
    if pack_path:
        argv += ["--pack-path", pack_path]
    proc = subprocess.Popen(argv, stdin=subprocess.DEVNULL)

    def stop():
        proc.kill()
        proc.wait()

    test.addCleanup(stop)
    if not support.wait_until(lambda: _answers(sock), 10):
        test.fail("the fake engine did not start")
    return sock


def _answers(sock):
    try:
        return client.request(sock, "GET", "/health")[0] == 200
    except client.EngineError:
        return False


class ToolsTest(unittest.TestCase):
    def setUp(self):
        self.sock = start_fake_engine(self)
        self.ext = FakeExt(self.sock)

    def call(self, name, args=None):
        params = {"contribution": name}
        if args is not None:
            params["args"] = args
        return tools.call(self.ext, params)

    def test_status_never_carries_a_key(self):
        res = self.call("avatar2d_status", {})
        self.assertEqual(set(res), {"text"})
        doc = json.loads(res["text"])
        self.assertEqual(doc["extension"]["state"], "ready")
        self.assertEqual(doc["engine"]["pack"], "geo")
        self.assertEqual(doc["engine"]["service"], {"url": "http://127.0.0.1:18792/launch", "key_set": True})
        self.assertNotIn("fake-service-key-for-tests", res["text"])

    def test_packs_and_versions(self):
        doc = json.loads(self.call("avatar2d_packs")["text"])
        self.assertEqual(doc["count"], 2)
        self.assertEqual([p["id"] for p in doc["packs"]], ["geo", "geo-night"])
        self.assertNotIn("versions", doc["packs"][0])
        self.assertIs(doc["pack_path_in_use"], False)
        doc = json.loads(self.call("avatar2d_packs", {"versions": True})["text"])
        self.assertEqual(doc["packs"][0]["versions"], [2])

    def test_packs_say_when_the_local_directory_is_in_force(self):
        ext = FakeExt(start_fake_engine(self, pack_path="/srv/packs/local"))
        doc = json.loads(tools.call(ext, {"contribution": "avatar2d_packs"})["text"])
        self.assertIs(doc["pack_path_in_use"], True)
        self.assertEqual([p["source"] for p in doc["packs"]], ["upload", "upload", "local"])

    def test_bad_arguments_and_unknown_tools(self):
        for name, args, code in (("avatar2d_status", {"x": 1}, "invalid_args"),
                                 ("avatar2d_packs", {"versions": "yes"}, "invalid_args"),
                                 ("avatar2d_packs", {"pack": "geo"}, "invalid_args"),
                                 ("avatar2d_packs", [1], "invalid_args"),
                                 ("avatar2d_pack", {}, "no_contribution"),
                                 (None, {}, "no_contribution")):
            with self.assertRaises(RpcError, msg=repr((name, args))) as e:
                tools.call(self.ext, {"contribution": name, "args": args})
            self.assertEqual(e.exception.code, code)

    def test_not_ready(self):
        ext = FakeExt(self.sock, state="installing",
                      status={"state": "installing", "message": "正在安装", "done": 2, "total": 16})
        doc = json.loads(tools.call(ext, {"contribution": "avatar2d_status"})["text"])
        self.assertEqual(doc, {"extension": {"state": "installing", "message": "正在安装", "done": 2, "total": 16}})
        with self.assertRaises(RpcError) as e:
            tools.call(ext, {"contribution": "avatar2d_packs"})
        self.assertEqual(e.exception.code, "not_ready")
        self.assertIn("installing", e.exception.message)

    def test_engine_gone(self):
        ext = FakeExt(os.path.join(support.short_tempdir(self), "none.sock"))
        doc = json.loads(tools.call(ext, {"contribution": "avatar2d_status"})["text"])
        self.assertIn("engine_error", doc)
        with self.assertRaises(RpcError) as e:
            tools.call(ext, {"contribution": "avatar2d_packs"})
        self.assertEqual(e.exception.code, "engine_error")

    def test_redact(self):
        self.assertEqual(tools.redact({"key": 1, "api_key": 2, "Token": 3, "key_set": True, "keys": 4,
                                       "a": [{"secret": 5, "b": 6}]}),
                         {"key_set": True, "keys": 4, "a": [{"b": 6}]})


if __name__ == "__main__":
    unittest.main()
