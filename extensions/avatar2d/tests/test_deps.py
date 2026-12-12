"""The dependency installer with a fake pip: the interpreter choice, progress, success, failures and retry."""
import io
import os
import shutil
import subprocess
import threading
import unittest
from collections import namedtuple
from unittest import mock

import support
from avatar2d import deps

Usage = namedtuple("Usage", "total used free")
PLENTY = Usage(10 ** 12, 0, 10 ** 11)
PIP_LINES = [
    "Collecting aiofiles==25.1.0 (from -r requirements.txt (line 9))",
    "  Downloading aiofiles-25.1.0-py3-none-any.whl (14 kB)",
    "Collecting numpy==2.2.6 (from -r requirements.txt (line 500))",
    "Installing collected packages: numpy, aiofiles",
    "Successfully installed aiofiles-25.1.0 numpy-2.2.6",
]


class FakePip:
    """A Popen stand-in for pip install: prints lines, creates --target on success."""
    calls = []

    def __init__(self, lines, code=0, block=None):
        self.lines, self.code, self.block = lines, code, block

    def __call__(self, argv, **kw):
        FakePip.calls.append((argv, kw))
        target = argv[argv.index("--target") + 1]
        me = self

        class Proc:
            returncode = None

            def __init__(self):
                data = "".join(line + "\n" for line in me.lines).encode()
                self.stdout = io.BytesIO(data)
                self.killed = threading.Event()

            def wait(self, timeout=None):
                if me.block is not None:
                    me.block.wait(10)
                if me.code == 0 and not self.killed.is_set():
                    os.makedirs(os.path.join(target, "numpy"), exist_ok=True)
                self.returncode = -9 if self.killed.is_set() else me.code
                return self.returncode

            def poll(self):
                return self.returncode

            def kill(self):
                self.killed.set()
                if me.block is not None:
                    me.block.set()

        return Proc()


def run_ok(argv, **kw):
    return subprocess.CompletedProcess(argv, 0, b"", b"")


def run_no_pip(argv, **kw):
    return subprocess.CompletedProcess(argv, 1 if argv[1:3] == ["-m", "pip"] else 0, b"", b"")


class ChoosePythonTest(unittest.TestCase):
    def test_this_python_when_supported(self):
        self.assertEqual(deps.choose_python(("/x/python", (3, 12))), ("/x/python", (3, 12)))

    def test_falls_back_to_a_versioned_python_on_path(self):
        found = {"python3.11": "/opt/bin/python3.11", "python3.13": "/opt/bin/python3.13"}

        def run(argv, **kw):
            v = argv[0].rsplit("python", 1)[1]
            return subprocess.CompletedProcess(argv, 0, ("%s %s" % tuple(v.split("."))).encode(), b"")

        # 3.13 first: the newest one that is supported.
        self.assertEqual(deps.choose_python(("/usr/bin/python3", (3, 9)), which=found.get, run=run),
                         ("/opt/bin/python3.13", (3, 13)))
        self.assertEqual(deps.choose_python(("/usr/bin/python3", (3, 14)), which=lambda n: None, run=run),
                         (None, (3, 14)))

    def test_supported_range(self):
        self.assertFalse(deps.supported((3, 9)))
        self.assertTrue(deps.supported((3, 10)))
        self.assertTrue(deps.supported((3, 13)))
        self.assertFalse(deps.supported((3, 14)))

    def test_scrub_removes_credentials(self):
        line = "ProxyError('Cannot connect to proxy http://ext:s3cret-credential@127.0.0.1:3128')"
        self.assertNotIn("s3cret", deps.scrub(line))
        self.assertEqual(len(deps.scrub("x" * 500)), 200)


class InstallerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.root = os.path.join(self.tmp, "pkg")
        os.mkdir(self.root)
        shutil.copy(os.path.join(support.ROOT, "requirements.txt"), self.root)
        self.data = os.path.join(self.tmp, "data")
        os.mkdir(self.data)
        self.changes = []
        FakePip.calls = []

    def installer(self, popen, run=run_ok, python=("/x/python3.11", (3, 11)), usage=PLENTY, **kw):
        inst = deps.Installer(self.root, self.data, on_change=lambda: self.changes.append(None), popen=popen,
                              run=run, python=python, disk_usage=lambda p: usage, **kw)
        self.addCleanup(inst.stop)
        return inst

    def test_installs_into_a_digest_directory_and_cleans_up(self):
        stale = os.path.join(self.data, "cache", "deps-py310-000000000000")
        os.makedirs(stale)
        inst = self.installer(FakePip(PIP_LINES))
        inst.start()
        self.assertTrue(inst.wait(10))
        self.assertEqual(inst.status()["state"], "ready")
        self.assertRegex(os.path.basename(inst.path), r"^deps-py311-[0-9a-f]{12}$")
        self.assertTrue(os.path.isdir(os.path.join(inst.path, "numpy")))
        self.assertFalse(os.path.exists(stale))
        self.assertFalse(os.path.exists(inst.path + ".new"))
        argv, kw = FakePip.calls[0]
        self.assertEqual(argv[:4], ["/x/python3.11", "-m", "pip", "install"])
        for flag in ("--require-hashes", "--only-binary=:all:"):
            self.assertIn(flag, argv)
        self.assertEqual(argv[argv.index("--index-url") + 1], "https://pypi.org/simple")
        self.assertEqual(argv[-2:], ["-r", os.path.join(self.root, "requirements.txt")])
        self.assertEqual(kw["env"]["PIP_CONFIG_FILE"], os.devnull)
        self.assertIs(kw["stdin"], subprocess.DEVNULL)
        self.assertTrue(self.changes)
        # A second start finds the directory and runs no pip.
        again = self.installer(FakePip([], code=1))
        again.start()
        self.assertTrue(again.wait(10))
        self.assertEqual(len(FakePip.calls), 1)

    def test_progress_while_installing(self):
        gate = threading.Event()
        inst = self.installer(FakePip(PIP_LINES, block=gate))
        inst.start()
        self.assertTrue(support.wait_until(lambda: inst.status().get("phase") == "installing", 5))
        st = inst.status()
        self.assertEqual((st["state"], st["done"]), ("installing", 2))
        self.assertGreaterEqual(st["total"], 15)
        self.assertFalse(inst.ready())
        gate.set()
        self.assertTrue(inst.wait(10))

    def test_failure_reports_why_and_retry_tries_again(self):
        lines = ["Collecting numpy==2.2.6",
                 "ERROR: Could not install: ProxyError http://ext:s3cret@127.0.0.1:3128 refused"]
        pip = FakePip(lines, code=1)
        inst = self.installer(pip)
        inst.start()
        self.assertTrue(support.wait_until(lambda: "自动重试" in inst.status().get("message", ""), 5))
        st = inst.status()
        self.assertEqual(st["state"], "error")
        self.assertIn("pip 没装上依赖", st["message"])
        self.assertIn("自动重试", st["message"])
        self.assertNotIn("s3cret", st["message"])
        self.assertFalse(os.path.exists(os.path.join(self.data, "cache")) and
                         any(n.endswith(".new") for n in os.listdir(os.path.join(self.data, "cache"))))
        pip.code, pip.lines = 0, PIP_LINES
        inst.retry()
        self.assertTrue(inst.wait(10))
        self.assertEqual(len(FakePip.calls), 2)

    def test_no_wheel_for_this_system_says_it_is_unsupported(self):
        # pip's own words on macOS 14 for the pinned opencv (its 5.1 wheels need macOS 15).
        lines = ["Collecting aiofiles==25.1.0 (from -r requirements.txt (line 10))",
                 "ERROR: Ignored the following yanked versions: 4.5.5.62, 4.7.0.68, 4.8.0.74",
                 "ERROR: Could not find a version that satisfies the requirement opencv-python-headless==5.1.0.95 "
                 "(from versions: 4.10.0.84, 4.11.0.86, 5.0.0.93)",
                 "ERROR: No matching distribution found for opencv-python-headless==5.1.0.95"]
        inst = self.installer(FakePip(lines, code=1))
        inst.start()
        self.assertTrue(support.wait_until(lambda: inst.status()["state"] == "error", 5))
        st = inst.status()
        self.assertEqual(st["phase"], "platform")
        self.assertIn("不受支持", st["message"])
        self.assertIn("opencv-python-headless", st["message"])
        self.assertIn("macOS 15", st["message"])
        self.assertIn("glibc 2.28", st["message"])
        self.assertNotIn("pypi.org", st["message"])  # not the network
        self.assertNotIn("自动重试", st["message"])  # a retry finds the same files
        self.assertEqual(len(FakePip.calls), 1)

    def test_no_match_after_network_errors_is_the_network(self):
        lines = ["WARNING: Retrying (Retry(total=0, connect=None, read=None, redirect=None, status=None)) after "
                 "connection broken by 'NewConnectionError(\"Failed to establish a new connection: [Errno 61] "
                 "Connection refused\")': /simple/aiofiles/",
                 "ERROR: Could not find a version that satisfies the requirement aiofiles==25.1.0 "
                 "(from versions: none)",
                 "ERROR: No matching distribution found for aiofiles==25.1.0"]
        inst = self.installer(FakePip(lines, code=1))
        inst.start()
        self.assertTrue(support.wait_until(lambda: "自动重试" in inst.status().get("message", ""), 5))
        st = inst.status()
        self.assertEqual(st["phase"], "failed")
        self.assertIn("pypi.org", st["message"])

    def test_this_system(self):
        self.assertEqual(deps.this_system(lambda: "Darwin", lambda: "arm64", lambda: ("14.6", "", ""), None),
                         "macOS 14.6 arm64")
        self.assertEqual(deps.this_system(lambda: "Linux", lambda: "x86_64", None, lambda: ("glibc", "2.27")),
                         "Linux glibc 2.27 x86_64")
        self.assertIn("musl", deps.this_system(lambda: "Linux", lambda: "aarch64", None, lambda: ("", "")))

    def test_unsupported_python_waits_for_the_owner(self):
        inst = self.installer(FakePip(PIP_LINES), python=(None, (3, 9)))
        inst.start()
        self.assertTrue(support.wait_until(lambda: inst.status()["state"] == "error", 5))
        st = inst.status()
        self.assertEqual(st["phase"], "python")
        self.assertIn("3.10 到 3.13", st["message"])
        self.assertIn("3.9", st["message"])
        self.assertNotIn("自动重试", st["message"])
        self.assertEqual(FakePip.calls, [])

    def test_no_pip_and_no_disk(self):
        inst = self.installer(FakePip(PIP_LINES), run=run_no_pip)
        inst.start()
        self.assertTrue(support.wait_until(lambda: inst.status()["state"] == "error", 5))
        self.assertEqual(inst.status()["phase"], "pip")
        inst.stop()
        full = self.installer(FakePip(PIP_LINES), usage=Usage(10 ** 12, 0, 100 * 1024 * 1024))
        full.start()
        self.assertTrue(support.wait_until(lambda: full.status()["state"] == "error", 5))
        self.assertEqual(full.status()["phase"], "disk")
        self.assertIn("100 MB", full.status()["message"])
        self.assertEqual(FakePip.calls, [])

    def test_stop_kills_pip(self):
        gate = threading.Event()
        inst = self.installer(FakePip(PIP_LINES, block=gate))
        inst.start()
        self.assertTrue(support.wait_until(lambda: inst._proc is not None, 5))
        inst.stop()
        self.assertTrue(gate.wait(2))
        self.assertFalse(inst.wait(1))
        self.assertFalse(inst.ready())

    def test_preinstalled(self):
        pre = deps.Preinstalled(python="/x/py", path="/x/deps", version=(3, 12))
        self.assertTrue(pre.wait(0))
        self.assertEqual(pre.status()["python"], "3.12")


if __name__ == "__main__":
    unittest.main()
