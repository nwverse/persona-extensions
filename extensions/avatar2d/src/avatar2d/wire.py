"""The extension protocol's transport: one JSON message per line on stdin/stdout (Persona's docs/extensions/extensions.md,
"Process extension protocol"). Requests are {"id", "method", "params"}, answers {"id", "result"} or
{"id", "error": {"message", "code"?}}, events {"event", "params"}.
"""
import json
import threading
from concurrent.futures import ThreadPoolExecutor

# Answered on the reader thread itself, in order: the hub may send a call right after initialize without waiting for
# its answer, and that call must find the extension initialized.
INLINE = ("initialize", "manifest")


class RpcError(Exception):
    """An error answer. message is for people and never carries a secret, a path of the owner's or a request body."""

    def __init__(self, message, code=""):
        super().__init__(message)
        self.message = message
        self.code = code


class Peer:
    """Reads requests and answers from reader and writes to writer. Each request other than INLINE runs on a worker
    thread, so a slow page render never holds up a ping."""

    def __init__(self, reader, writer, handle, workers=8):
        self._reader = reader
        self._writer = writer
        self._handle = handle
        self._write_lock = threading.Lock()
        self._calls_lock = threading.Lock()
        self._calls = {}
        self._next = 0
        self._pool = ThreadPoolExecutor(max_workers=workers, thread_name_prefix="avatar2d-rpc")
        self.closed = threading.Event()

    def serve(self):
        """Runs until the hub closes the stream, then lets running requests finish (briefly) and returns."""
        try:
            for line in self._reader:
                line = line.strip()
                if not line:
                    continue
                try:
                    msg = json.loads(line)
                except ValueError:
                    continue
                if not isinstance(msg, dict):
                    continue
                if msg.get("method"):
                    if msg["method"] in INLINE:
                        self._answer(msg)
                    else:
                        self._pool.submit(self._answer, msg)
                elif msg.get("id") is not None and not msg.get("event"):
                    self._resolve(msg)
        finally:
            self.closed.set()
            self._pool.shutdown(wait=False)
            with self._calls_lock:
                pending, self._calls = list(self._calls.values()), {}
            for call in pending:
                call["answer"] = {"error": {"message": "the hub closed the connection", "code": "closed"}}
                call["done"].set()

    def _answer(self, msg):
        if msg.get("id") is None:
            return  # a notification: nobody waits for an answer
        out = {"id": msg["id"]}
        try:
            params = msg.get("params")
            out["result"] = self._handle(msg["method"], params if isinstance(params, dict) else {})
        except RpcError as e:
            out["error"] = {"message": e.message}
            if e.code:
                out["error"]["code"] = e.code
        except Exception as e:  # noqa: BLE001  a bug must not leave the hub waiting; the type alone says nothing private
            out["error"] = {"message": "内部错误（%s）" % type(e).__name__}
        self._write(out)

    def _resolve(self, msg):
        with self._calls_lock:
            call = self._calls.pop(msg["id"], None)
        if call is not None:
            call["answer"] = msg
            call["done"].set()

    def _write(self, msg):
        line = json.dumps(msg, ensure_ascii=False, separators=(",", ":")) + "\n"
        with self._write_lock:
            try:
                self._writer.write(line)
                self._writer.flush()
            except (OSError, ValueError):
                pass  # the hub is gone; serve() ends on its own when stdin closes

    def call(self, method, params, timeout=30):
        """Asks the hub and waits for its answer."""
        with self._calls_lock:
            self._next += 1
            key = "a%d" % self._next
            call = {"done": threading.Event(), "answer": None}
            self._calls[key] = call
        self._write({"id": key, "method": method, "params": params})
        if not call["done"].wait(timeout):
            with self._calls_lock:
                self._calls.pop(key, None)
            raise RpcError("the hub did not answer %s" % method, "timeout")
        answer = call["answer"]
        if answer.get("error"):
            raise RpcError(answer["error"].get("message", ""), answer["error"].get("code", ""))
        return answer.get("result") or {}

    def emit(self, event, params):
        """Tells the hub something, without an answer (for example ui.invalidate)."""
        if not self.closed.is_set():
            self._write({"event": event, "params": params})
