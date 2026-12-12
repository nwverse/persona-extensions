"""Shared test helpers: paths, a short temporary directory (unix socket paths are limited to ~104 bytes) and the fake
engine. Standard library only; nothing here touches the network."""
import os
import shutil
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
SRC = os.path.join(ROOT, "src")
FAKE_ENGINE = os.path.join(HERE, "fake_engine.py")
if SRC not in sys.path:
    sys.path.insert(0, SRC)


def short_tempdir(test):
    """A fresh directory under /tmp (short enough for a socket path), removed after the test."""
    base = "/tmp" if os.path.isdir("/tmp") else None
    d = tempfile.mkdtemp(prefix="a2d-", dir=base)
    test.addCleanup(shutil.rmtree, d, True)
    return d


def wait_until(predicate, timeout=10.0, step=0.05):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if predicate():
            return True
        time.sleep(step)
    return predicate()


def read_records(path):
    import json
    try:
        with open(path) as f:
            return [json.loads(line) for line in f if line.strip()]
    except FileNotFoundError:
        return []
