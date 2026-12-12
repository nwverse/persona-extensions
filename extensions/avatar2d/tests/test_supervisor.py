"""The supervisor against the fake engine (tests/fake_engine.py): handover, command line, restart, hang, stop."""
import os
import socket
import sys
import threading
import time
import unittest
from unittest import mock

import support
from avatar2d import client, config, deps, supervisor


class BlockedDeps:
    """Dependencies that are still installing until released (or stopped)."""

    def __init__(self):
        self.python, self.path, self.version = sys.executable, "", (3, 11)
        self.release = threading.Event()
        self.stopped = threading.Event()
        self.retried = 0

    def status(self):
        return {"state": "installing", "phase": "downloading", "done": 1, "total": 16, "message": "正在安装"}

    def ready(self):
        return self.release.is_set()

    def wait(self, timeout=None):
        while not self.release.is_set():
            if self.stopped.wait(0.05):
                return False
        return True

    def start(self):
        pass

    def retry(self):
        self.retried += 1

    def stop(self):
        self.stopped.set()


class SupervisorTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.data = os.path.join(self.tmp, "data")
        self.sock = os.path.join(self.tmp, "ext.sock")
        self.record = os.path.join(self.tmp, "record.jsonl")
        self.env = mock.patch.dict(os.environ, {"FAKE_ENGINE_RECORD": self.record})
        self.env.start()
        self.addCleanup(self.env.stop)
        for name, value in (("BACKOFF_FIRST", 0.2), ("HEALTH_EVERY", 0.3)):
            patcher = mock.patch.object(supervisor, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.changes = 0

    def make(self, settings=None, dep=None, settings_error=None):
        def changed():
            self.changes += 1

        sup = supervisor.Supervisor(self.data, self.sock, settings or config.Settings(listen="127.0.0.1:18791",
                                                                                     max_sessions=3, quality="512"),
                                    dep or deps.Preinstalled(path="/opt/fake-deps"), support.SRC,
                                    launcher=[sys.executable, support.FAKE_ENGINE], on_change=changed,
                                    settings_error=settings_error)
        self.addCleanup(sup.stop)
        return sup

    def starts(self):
        return [r for r in support.read_records(self.record) if r["event"] == "start"]

    def test_starts_the_engine_with_the_contract_command_line(self):
        sup = self.make()
        sup.start()
        self.assertTrue(support.wait_until(sup.ready, 10), sup.status())
        self.assertFalse(sup.boot.running)  # the engine has the socket now
        start = self.starts()[0]
        self.assertEqual(start["argv"], ["--data-dir", self.data, "--listen", "127.0.0.1:18791", "--mgmt-socket",
                                         self.sock, "--max-sessions", "3", "--quality", "512", "--logdir",
                                         os.path.join(self.data, "logs")])
        self.assertEqual(start["pythonpath"].split(os.pathsep), ["/opt/fake-deps", support.SRC])
        self.assertEqual(os.path.realpath(start["cwd"]), os.path.realpath(support.SRC))
        self.assertTrue(os.path.isdir(os.path.join(self.data, "logs")))
        self.assertEqual(client.Engine(self.sock).health()["state"], "ready")
        self.assertEqual(sup.status()["state"], "ready")
        self.assertGreater(self.changes, 0)

    def test_real_command_is_python_m_rig2d_service(self):
        sup = supervisor.Supervisor(self.data, self.sock, config.Settings(pack_path="/srv/pack"),
                                    deps.Preinstalled(python="/x/python3.12", path="/d"), support.SRC)
        argv = sup.command()
        self.assertEqual(argv[:3], ["/x/python3.12", "-m", "rig2d.service"])
        self.assertEqual(argv[-2:], ["--pack-path", "/srv/pack"])
        env = sup.environment()
        self.assertEqual(env["PYTHONPATH"], "/d" + os.pathsep + support.SRC)
        self.assertEqual(env["PYTHONNOUSERSITE"], "1")

    def test_stop_terminates_within_five_seconds(self):
        sup = self.make()
        sup.start()
        self.assertTrue(support.wait_until(sup.ready, 10))
        t = time.monotonic()
        sup.stop()
        self.assertLess(time.monotonic() - t, 5.0)
        self.assertIn({"event": "term"}, support.read_records(self.record))
        self.assertFalse(os.path.exists(self.sock))
        self.assertEqual(sup.status()["state"], "stopped")

    def test_stop_kills_an_engine_that_ignores_sigterm(self):
        os.environ["FAKE_ENGINE_IGNORE_TERM"] = "1"
        with mock.patch.object(supervisor, "TERM_SECONDS", 1.0):
            sup = self.make()
            sup.start()
            self.assertTrue(support.wait_until(sup.ready, 10))
            pid = self.starts()[0]["pid"]
            t = time.monotonic()
            sup.stop()
            self.assertLess(time.monotonic() - t, 5.0)
        self.assertTrue(support.wait_until(lambda: not _alive(pid), 3))

    def test_restarts_after_a_crash(self):
        os.environ["FAKE_ENGINE_CRASH_ONCE"] = os.path.join(self.tmp, "crashed")
        sup = self.make()
        sup.start()
        self.assertTrue(support.wait_until(sup.ready, 15), sup.status())
        self.assertEqual(len(self.starts()), 2)
        st = sup.status()
        self.assertEqual((st["restarts"], st["last_exit"]), (1, 3))

    def test_an_engine_that_keeps_failing_leaves_the_reason_on_the_socket(self):
        os.environ["FAKE_ENGINE_EXIT"] = "5"
        sup = self.make()
        sup.start()
        self.assertTrue(support.wait_until(lambda: "退出码 5" in sup.status().get("message", ""), 10))
        self.assertTrue(support.wait_until(lambda: sup.boot.running, 5))
        status, doc = client.request(self.sock, "GET", "/health")
        self.assertEqual(status, 200)
        self.assertEqual(doc["state"], "error")
        self.assertIn("秒后重启", doc["message"])
        self.assertEqual(client.request(self.sock, "GET", "/packs")[0], 503)

    def test_an_engine_that_never_gets_ready_is_restarted(self):
        os.environ["FAKE_ENGINE_SLOW"] = "30"
        with mock.patch.object(supervisor, "READY_SECONDS", 1.0), mock.patch.object(supervisor, "TERM_SECONDS", 1.0):
            sup = self.make()
            sup.start()
            self.assertTrue(support.wait_until(lambda: "没有准备好" in sup.status().get("message", ""), 10),
                            sup.status())

    def test_waits_for_the_dependencies_and_answers_meanwhile(self):
        dep = BlockedDeps()
        sup = self.make(dep=dep)
        sup.start()
        self.assertTrue(support.wait_until(lambda: sup.boot.running, 5))
        self.assertEqual(client.request(self.sock, "GET", "/health")[1]["state"], "installing")
        self.assertEqual(self.starts(), [])
        sup.retry()
        self.assertEqual(dep.retried, 1)
        dep.release.set()
        self.assertTrue(support.wait_until(sup.ready, 10))

    def test_stop_while_installing(self):
        dep = BlockedDeps()
        sup = self.make(dep=dep)
        sup.start()
        self.assertTrue(support.wait_until(lambda: sup.boot.running, 5))
        t = time.monotonic()
        sup.stop()
        self.assertLess(time.monotonic() - t, 2.0)
        self.assertTrue(dep.stopped.is_set())
        self.assertFalse(os.path.exists(self.sock))
        self.assertEqual(self.starts(), [])

    def test_ready_dependencies_without_an_engine_are_starting_not_ready(self):
        # Between "dependencies ready" and a ready engine nothing may claim "ready" (the page, the tools, /health).
        sup = self.make()
        st = sup.status()
        self.assertEqual((st["state"], st["message"]), ("starting", supervisor.STARTING))
        self.assertFalse(sup.ready())
        sup.boot.start()
        self.assertEqual(client.request(self.sock, "GET", "/health")[1]["state"], "starting")

    def test_a_taken_port_is_reported_in_plain_words_and_retried(self):
        holder, listen = _hold_a_port()
        sup = self.make(settings=config.Settings(listen=listen))
        sup.start()
        self.assertTrue(support.wait_until(lambda: sup.status().get("phase") == "port", 10), sup.status())
        st = sup.status()
        self.assertEqual(st["state"], "error")
        self.assertIn("服务地址 %s 已被别的程序占用" % listen, st["message"])
        self.assertIn("在设置里换一个端口", st["message"])
        self.assertEqual(self.starts(), [])  # no engine spawned only to fail
        self.assertEqual(client.request(self.sock, "GET", "/health")[1]["phase"], "port")
        holder.close()  # the other program goes away: the next try starts the engine
        self.assertTrue(support.wait_until(sup.ready, 10), sup.status())
        self.assertEqual(len(self.starts()), 1)

    def test_an_engine_that_loses_the_port_after_the_probe_says_why(self):
        os.environ["FAKE_ENGINE_BIND"] = "1"  # the fake binds --listen like the real one and exits 1 when taken
        holder, listen = _hold_a_port()
        sup = self.make(settings=config.Settings(listen=listen))
        probes = []
        real = sup.port_problem

        def racing():  # the first probe sees a free port (taken in between), later ones the truth
            probes.append(1)
            return None if len(probes) == 1 else real()

        sup.port_problem = racing
        sup.start()
        self.assertTrue(support.wait_until(lambda: sup.status().get("phase") == "port", 10), sup.status())
        self.assertIn("已被别的程序占用", sup.status()["message"])
        self.assertEqual(sup.status()["last_exit"], 1)
        self.assertEqual(len(self.starts()), 1)
        holder.close()

    def test_a_free_port_left_in_time_wait_is_no_conflict(self):
        free, listen = _hold_a_port()
        free.close()
        host, _, port = listen.rpartition(":")
        # A connection the server side closes first leaves the port in TIME_WAIT, like a stopped engine's.
        server = socket.socket()
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        server.bind((host, int(port)))
        server.listen(1)
        c = socket.create_connection((host, int(port)))
        conn, _ = server.accept()
        conn.close()
        server.close()
        c.close()
        sup = self.make(settings=config.Settings(listen=listen))
        self.assertIsNone(sup.port_problem())

    def test_bad_settings_never_start_the_engine(self):
        sup = self.make(settings_error="「服务地址」只能是本机环回地址加端口。")
        sup.start()
        self.assertTrue(support.wait_until(lambda: sup.boot.running, 5))
        time.sleep(0.3)
        self.assertEqual(self.starts(), [])
        doc = client.request(self.sock, "GET", "/health")[1]
        self.assertEqual((doc["state"], doc["phase"]), ("error", "settings"))


def _hold_a_port():
    """(a listening socket on a free loopback port, "127.0.0.1:<port>"): another program holding the address."""
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    s.listen(1)
    return s, "127.0.0.1:%d" % s.getsockname()[1]


def _alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    # A zombie child of ours still answers kill(0); reap it if it is ours.
    try:
        done, _ = os.waitpid(pid, os.WNOHANG)
        return done == 0
    except ChildProcessError:
        return True


if __name__ == "__main__":
    unittest.main()
