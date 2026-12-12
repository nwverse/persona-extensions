"""The extension's HTTP while the engine is not running: on the unix socket the hub forwards to
(PERSONA_EXTENSION_SOCKET), GET /health answers the bootstrap state and every other request 503.

The hub forwards /api/v1/extensions/avatar2d/<path> to this socket. Once the dependencies are installed the supervisor
closes this server and the engine binds the same path for its management API; when the engine is down (a crash, the
backoff before a restart) this server takes the socket back, so a caller always gets an answer saying why.
"""
import json
import os
import socketserver
import stat
import threading
from http.server import BaseHTTPRequestHandler


def unlink_socket(path):
    """Removes a socket file left at path (by an engine that died or a previous run); anything else stays."""
    try:
        if stat.S_ISSOCK(os.lstat(path).st_mode):
            os.unlink(path)
    except OSError:
        pass


DRAIN_MOST = 1024 * 1024


class _Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True
    allow_reuse_address = False


class BootServer:
    """GET /health -> 200 {"state": ..., ...} from status(); any other request -> 503 {"error": "not_ready", ...}."""

    def __init__(self, path, status):
        self.path = path
        self._status = status
        self._server = None
        self._thread = None
        self._lock = threading.Lock()

    @property
    def running(self):
        return self._server is not None

    def start(self):
        with self._lock:
            if self._server is not None:
                return
            unlink_socket(self.path)
            os.makedirs(os.path.dirname(self.path) or ".", exist_ok=True)
            server = _Server(self.path, self._handler())
            try:
                os.chmod(self.path, 0o600)
            except OSError:
                pass
            self._server = server
            self._thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.2},
                                            name="avatar2d-boot-http", daemon=True)
            self._thread.start()

    def stop(self):
        """Stops serving and removes the socket file, so the engine can bind the path."""
        with self._lock:
            server, thread = self._server, self._thread
            self._server = self._thread = None
        if server is None:
            return
        server.shutdown()
        server.server_close()
        if thread is not None:
            thread.join(timeout=2)
        unlink_socket(self.path)

    def _handler(self):
        status = self._status

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"
            server_version = "avatar2d-boot"
            sys_version = ""
            timeout = 10  # a stalled caller cannot hold a thread for long

            def log_message(self, *args):  # paths and callers stay out of the log
                pass

            def _send(self, code, body):
                data = json.dumps(body, ensure_ascii=False).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json; charset=utf-8")
                self.send_header("Content-Length", str(len(data)))
                self.send_header("Cache-Control", "no-store")
                self.send_header("Connection", "close")
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(data)
                self.close_connection = True

            def _drain(self):
                """Reads a small request body before answering, so the caller gets the 503 rather than a broken pipe
                while it is still sending; a large one (an upload) is not read: the connection just closes."""
                try:
                    n = int(self.headers.get("Content-Length") or 0)
                except ValueError:
                    return
                while 0 < n <= DRAIN_MOST:
                    chunk = self.rfile.read(min(n, 65536))
                    if not chunk:
                        return
                    n -= len(chunk)

            def _answer(self):
                try:
                    self._drain()
                except OSError:
                    return
                path = self.path.split("?", 1)[0]
                st = status()
                if self.command in ("GET", "HEAD") and path == "/health":
                    self._send(200, st)
                    return
                self._send(503, {"error": "not_ready", "state": st.get("state"),
                                 "message": st.get("message") or "数字人引擎还没准备好。"})

            do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = do_PATCH = _answer

        return Handler

