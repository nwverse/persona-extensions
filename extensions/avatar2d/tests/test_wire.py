"""The protocol transport and the handshake, in process: manifest before initialize, ordering, errors."""
import io
import json
import unittest

import support  # noqa: F401  (puts src on sys.path)
from avatar2d.main import Extension, load_manifest
from avatar2d.wire import Peer, RpcError


def converse(handle, *messages):
    """Runs a Peer over the messages (one JSON per line) and returns its output, answers by id and events."""
    reader = io.StringIO("".join(json.dumps(m) + "\n" for m in messages))
    writer = io.StringIO()
    peer = Peer(reader, writer, handle)
    peer.serve()
    peer._pool.shutdown(wait=True)
    out = [json.loads(line) for line in writer.getvalue().splitlines()]
    return {m["id"]: m for m in out if "id" in m}, [m for m in out if "event" in m]


class PeerTest(unittest.TestCase):
    def test_answers_results_errors_and_bugs(self):
        def handle(method, params):
            if method == "ok":
                return {"echo": params.get("x")}
            if method == "refused":
                raise RpcError("no", "permission_denied")
            raise KeyError("a private detail")

        answers, _ = converse(handle, {"id": 1, "method": "ok", "params": {"x": 7}},
                              {"id": 2, "method": "refused"}, {"id": 3, "method": "bug"})
        self.assertEqual(answers[1]["result"], {"echo": 7})
        self.assertEqual(answers[2]["error"], {"message": "no", "code": "permission_denied"})
        self.assertNotIn("private", answers[3]["error"]["message"])
        self.assertIn("KeyError", answers[3]["error"]["message"])

    def test_skips_garbage_and_notifications(self):
        reader = io.StringIO('not json\n[1,2]\n\n{"method": "ping"}\n{"id": 9, "method": "ping"}\n')
        writer = io.StringIO()
        peer = Peer(reader, writer, lambda m, p: {})
        peer.serve()
        peer._pool.shutdown(wait=True)
        lines = [json.loads(line) for line in writer.getvalue().splitlines()]
        self.assertEqual(lines, [{"id": 9, "result": {}}])

    def test_initialize_is_answered_before_the_next_call_runs(self):
        order = []

        def handle(method, params):
            order.append(method)
            if method == "initialize":
                import time
                time.sleep(0.2)  # a slow initialize must still come first
            return {}

        converse(handle, {"id": 1, "method": "initialize"}, {"id": 2, "method": "ping"})
        self.assertEqual(order, ["initialize", "ping"])


class FakeSupervisor:
    def __init__(self, data_dir, socket_path, settings, deps, src_dir, **kw):
        self.args = (data_dir, socket_path, settings, src_dir, kw)
        self.deps = deps
        self.started = self.stopped = False

    def start(self):
        self.started = True

    def stop(self):
        self.stopped = True

    def status(self):
        return {"state": "installing", "message": "正在安装"}

    def ready(self):
        return False


class HandshakeTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.ext = Extension(load_manifest(support.ROOT), root=support.ROOT,
                             make_deps=lambda root, data, cb: object(), make_supervisor=FakeSupervisor)

    def init(self, **extra):
        params = {"protocol": 1, "extension": {"id": "avatar2d", "data_dir": self.tmp + "/data"},
                  "config": {}}
        params.update(extra)
        return self.ext.handle("initialize", params)

    def test_manifest_before_initialize_and_nothing_else(self):
        m = self.ext.handle("manifest", {})
        self.assertEqual(m["id"], "avatar2d")
        for field in ("tags", "icon", "replaces"):
            self.assertNotIn(field, m)  # source-only fields never reach a runtime response
        with self.assertRaises(RpcError) as e:
            self.ext.handle("ping", {})
        self.assertEqual(e.exception.code, "not_initialized")

    def test_initialize_answers_identity_and_contributions(self):
        result = self.init()
        manifest = load_manifest(support.ROOT)
        self.assertEqual(result, {"protocol": 1, "id": "avatar2d", "version": manifest["version"],
                                  "contributes": manifest["contributes"]})
        self.assertTrue(self.ext.sup.started)
        self.assertEqual(self.ext.handle("ping", {}), {})
        # A second initialize does not start a second supervisor.
        first = self.ext.sup
        self.init()
        self.assertIs(self.ext.sup, first)

    def test_wrong_protocol(self):
        with self.assertRaises(RpcError) as e:
            self.ext.handle("initialize", {"protocol": 2})
        self.assertEqual(e.exception.code, "wrong_protocol")

    def test_data_dir_and_socket_from_params_or_environment(self):
        import os
        from unittest import mock
        with mock.patch.dict(os.environ, {"PERSONA_PLUGIN_DATA": self.tmp + "/old", "PERSONA_PLUGIN_SOCKET":
                                          self.tmp + "/old.sock"}, clear=False):
            for name in ("PERSONA_EXTENSION_DATA", "PERSONA_EXTENSION_SOCKET"):
                os.environ.pop(name, None)
            self.ext.handle("initialize", {"protocol": 1, "config": {}})
        data_dir, socket_path = self.ext.sup.args[0], self.ext.sup.args[1]
        self.assertEqual((data_dir, socket_path), (self.tmp + "/old", self.tmp + "/old.sock"))
        self.assertTrue(os.path.isdir(data_dir))

    def test_bad_settings_still_initialize(self):
        self.init(config={"listen": "0.0.0.0:18790"})
        self.assertIn("环回", self.ext.sup.args[4]["settings_error"])

    def test_unknown_method_and_no_write_tools(self):
        self.init()
        for method, code in (("connector.status", "unknown_method"), ("mcp_tools.describe", "no_contribution"),
                             ("mcp_tools.do", "no_contribution")):
            with self.assertRaises(RpcError) as e:
                self.ext.handle(method, {"contribution": "avatar2d_status"})
            self.assertEqual(e.exception.code, code)
        with self.assertRaises(RpcError) as e:
            self.ext.handle("ui.render", {"contribution": "other", "state": ""})
        self.assertEqual(e.exception.code, "no_contribution")

    def test_close_stops_the_supervisor(self):
        self.init()
        self.ext.close()
        self.assertTrue(self.ext.sup.stopped)


if __name__ == "__main__":
    unittest.main()
