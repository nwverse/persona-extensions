"""The bootstrap server: /health while the engine is not there, 503 for the rest, and the socket handover."""
import os
import socket
import unittest

import support
from avatar2d import boot_http, client


class BootServerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.path = os.path.join(self.tmp, "ext.sock")
        self.state = {"state": "installing", "phase": "downloading", "done": 3, "total": 16,
                      "message": "正在安装数字人引擎的依赖（约 130 MB）：3/16。"}
        self.server = boot_http.BootServer(self.path, lambda: dict(self.state))
        self.addCleanup(self.server.stop)

    def test_health_and_not_ready(self):
        self.server.start()
        self.assertTrue(self.server.running)
        self.assertEqual(os.stat(self.path).st_mode & 0o777, 0o600)
        status, doc = client.request(self.path, "GET", "/health")
        self.assertEqual((status, doc), (200, self.state))
        self.state = {"state": "error", "phase": "failed", "message": "pip 没装上依赖。"}
        self.assertEqual(client.request(self.path, "GET", "/health?x=1")[1]["state"], "error")
        for method, path in (("GET", "/packs"), ("POST", "/packs?name=a.zip"), ("PUT", "/active"),
                             ("DELETE", "/packs/x"), ("GET", "/service")):
            status, doc = client.request(self.path, method, path, body={} if method in ("POST", "PUT") else None)
            self.assertEqual(status, 503, path)
            self.assertEqual(doc["error"], "not_ready")
            self.assertEqual(doc["state"], "error")
            self.assertEqual(doc["message"], "pip 没装上依赖。")

    def test_stop_hands_the_path_over(self):
        self.server.start()
        self.server.stop()
        self.assertFalse(os.path.exists(self.path))
        self.assertFalse(self.server.running)
        # The engine can bind the same path now; then the server takes it back after the engine is gone.
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.bind(self.path)
        s.close()
        self.assertTrue(os.path.exists(self.path))  # a stale socket file, as a killed engine leaves it
        self.server.start()
        self.assertEqual(client.request(self.path, "GET", "/health")[0], 200)
        self.server.start()  # starting twice is harmless
        self.server.stop()
        self.server.stop()

    def test_never_removes_a_file_that_is_not_a_socket(self):
        with open(self.path, "w") as f:
            f.write("not a socket")
        boot_http.unlink_socket(self.path)
        self.assertTrue(os.path.isfile(self.path))
        with self.assertRaises(OSError):
            self.server.start()

    def test_unreachable_engine(self):
        with self.assertRaises(client.EngineError) as e:
            client.request(self.path, "GET", "/health")
        self.assertEqual(e.exception.status, 0)


if __name__ == "__main__":
    unittest.main()
