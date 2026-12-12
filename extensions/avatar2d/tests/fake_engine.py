#!/usr/bin/env python3
"""A stand-in for the engine (python -m rig2d.service) with the same command line, standard library only.

It serves a small management API on --mgmt-socket (the routes the extension uses, over two synthetic packs). Its
/packs answer has the shape the extension expects of the engine: list entries carry a "warnings" count, the details
(GET /packs/{id}) the import "report"; with --pack-path the directory is listed as a "local" pack and PUT /active is
refused (409 pack_path_set). Behaviour for tests, from the environment the supervisor passes through:
  FAKE_ENGINE_RECORD=<file>     append one JSON line per start: argv, PYTHONPATH, cwd; and {"event": "term"} on SIGTERM
  FAKE_ENGINE_CRASH_ONCE=<file> exit 3 at once unless <file> exists (it is created), so the first start crashes
  FAKE_ENGINE_EXIT=<code>       exit with code at once, every time
  FAKE_ENGINE_IGNORE_TERM=1     ignore SIGTERM (the supervisor must SIGKILL)
  FAKE_ENGINE_SLOW=<seconds>    wait this long before serving (a slow start)
  FAKE_ENGINE_BIND=1            bind --listen like the real contract service; exit 1 when it is taken
"""
import argparse
import json
import os
import signal
import socket
import socketserver
import sys
import time
from http.server import BaseHTTPRequestHandler
from urllib.parse import parse_qs, unquote, urlsplit

PACKS = [
    {"id": "geo", "label": "Geometric placeholder", "version": 2, "size": [512, 512], "bytes": 3 * 1024 * 1024,
     "variants": [{"id": "base", "label": "Default"}], "source": "upload", "active": True,
     "report": {"warnings": []}},
    {"id": "geo-night", "label": "Night shapes", "version": 1, "size": [720, 720], "bytes": 5 * 1024 * 1024,
     "variants": [{"id": "base", "label": "Default"}], "source": "upload", "active": False,
     "report": {"warnings": [{"code": "no_alpha", "message": "嘴型图没有透明背景。", "file": "mouth/A.png"},
                             {"code": "missing_shape", "message": "缺嘴型『O』。", "file": None}]}},
]
# The pack_path directory as the engine lists it: version 0, source "local". Its "active" follows the library's stored
# selection (which stays on a library pack), so the extension must not take a library pack's "active" as in use.
LOCAL = {"id": "local-geo", "label": "Local shapes", "version": 0, "size": [512, 512], "bytes": 2 * 1024 * 1024,
         "variants": [{"id": "base", "label": "Default"}], "source": "local", "active": False,
         "report": {"warnings": []}}
FAKE_KEY = "fake-service-key-for-tests"


def record(event):
    path = os.environ.get("FAKE_ENGINE_RECORD")
    if path:
        with open(path, "a") as f:
            f.write(json.dumps(event) + "\n")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data-dir", required=True)
    ap.add_argument("--listen", required=True)
    ap.add_argument("--mgmt-socket", required=True)
    ap.add_argument("--max-sessions", type=int, required=True)
    ap.add_argument("--quality", choices=["auto", "512", "720"], required=True)
    ap.add_argument("--logdir", required=True)
    ap.add_argument("--pack-path", default="")
    args = ap.parse_args()
    record({"event": "start", "argv": sys.argv[1:], "pythonpath": os.environ.get("PYTHONPATH", ""),
            "cwd": os.getcwd(), "pid": os.getpid()})
    once = os.environ.get("FAKE_ENGINE_CRASH_ONCE")
    if once and not os.path.exists(once):
        open(once, "w").close()
        sys.exit(3)
    if os.environ.get("FAKE_ENGINE_EXIT"):
        sys.exit(int(os.environ["FAKE_ENGINE_EXIT"]))

    def on_term(signum, frame):
        record({"event": "term"})
        if not os.environ.get("FAKE_ENGINE_IGNORE_TERM"):
            os._exit(0)

    signal.signal(signal.SIGTERM, on_term)
    time.sleep(float(os.environ.get("FAKE_ENGINE_SLOW") or 0))
    if os.environ.get("FAKE_ENGINE_BIND"):
        host, _, port = args.listen.rpartition(":")
        contract = socket.socket()
        contract.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            contract.bind((host, int(port)))
        except OSError:
            sys.exit(1)  # the real engine dies of the same OSError (its traceback goes to the hub's log)
        contract.listen(8)
    packs = [dict(p) for p in PACKS]
    if args.pack_path:
        packs.append(dict(LOCAL))

    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *a):
            pass

        def send(self, code, body):
            data = json.dumps(body).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(data)
            self.close_connection = True

        def body(self):
            n = int(self.headers.get("Content-Length") or 0)
            return json.loads(self.rfile.read(n) or b"{}")

        def find(self, pid):
            return next((p for p in packs if p["id"] == pid), None)

        def do_GET(self):
            u = urlsplit(self.path)
            active = next(p for p in packs if p["active"])
            health = {"state": "ready", "sessions": 0, "max_sessions": args.max_sessions, "pack": active["id"],
                      "version": active["version"]}
            if u.path == "/health":
                return self.send(200, health)
            if u.path == "/status":
                return self.send(200, dict(health, service={"url": "http://%s/launch" % args.listen, "key_set": True,
                                                            "key": FAKE_KEY},
                                           active={"pack": active["id"], "version": active["version"],
                                                   "label": active["label"], "source": "upload"},
                                           quality={"pick": 512, "fixed": args.quality != "auto"},
                                           library={"bytes": 8 * 1024 * 1024, "limit": 1024 ** 3}))
            if u.path == "/packs":
                versions = parse_qs(u.query).get("versions") == ["1"]
                out = []
                for p in packs:
                    entry = {k: v for k, v in p.items() if k != "report"}
                    entry["warnings"] = len(p["report"]["warnings"])
                    if versions:
                        entry["versions"] = [p["version"]]
                    out.append(entry)
                return self.send(200, {"packs": out, "pack_path": bool(args.pack_path)})
            if u.path.startswith("/packs/"):
                p = self.find(unquote(u.path[len("/packs/"):]))
                return self.send(200, p) if p else self.send(404, {"error": "unknown_pack", "message": "没有这个角色包。"})
            if u.path == "/service":
                return self.send(200, {"url": "http://%s/launch" % args.listen, "key": FAKE_KEY})
            self.send(404, {"error": "not_found", "message": "没有这个接口。"})

        def do_PUT(self):
            if self.path != "/active":
                return self.send(404, {"error": "not_found", "message": "没有这个接口。"})
            if args.pack_path:
                return self.send(409, {"error": "pack_path_set", "message": "设置里填了本机角色包目录，正在用它。"})
            p = self.find(self.body().get("pack"))
            if p is None:
                return self.send(404, {"error": "unknown_pack", "message": "没有这个角色包。"})
            for q in packs:
                q["active"] = q is p
            self.send(200, {"pack": p["id"], "version": p["version"], "when": "next_call"})

        def do_DELETE(self):
            pid = unquote(self.path[len("/packs/"):]) if self.path.startswith("/packs/") else None
            p = self.find(pid) if pid else None
            if p is None:
                return self.send(404, {"error": "unknown_pack", "message": "没有这个角色包。"})
            if p["active"]:
                return self.send(409, {"error": "in_use", "message": "这是当前角色，不能删除。"})
            packs.remove(p)
            self.send(200, {"deleted": pid})

    class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
        daemon_threads = True

    try:
        os.unlink(args.mgmt_socket)
    except FileNotFoundError:
        pass
    server = Server(args.mgmt_socket, Handler)
    server.serve_forever(poll_interval=0.1)


if __name__ == "__main__":
    main()
