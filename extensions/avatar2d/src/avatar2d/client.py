"""A client of the engine's management API, on the same unix socket the hub forwards to.

The extension's own calls carry no X-Persona-Role header, which the engine takes as the extension manager's (allowed);
the hub's forwarded calls carry the caller's role. Routes: the engine's rig2d/mgmt.py.
"""
import http.client
import json
import socket
from urllib.parse import quote, urlencode

TIMEOUT = 5.0
BODY_MOST = 4 * 1024 * 1024


class EngineError(Exception):
    """The engine could not be reached (status 0) or answered an error. message is the engine's plain sentence."""

    def __init__(self, status, code, message):
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message


class _UnixConnection(http.client.HTTPConnection):
    def __init__(self, path, timeout):
        super().__init__("localhost", timeout=timeout)
        self._path = path

    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(self.timeout)
        try:
            s.connect(self._path)
        except OSError:
            s.close()
            raise
        self.sock = s


def request(path, method, url, body=None, timeout=TIMEOUT):
    """(status, decoded JSON or None) of one request on the unix socket at path; EngineError(0, …) when unreachable."""
    conn = _UnixConnection(path, timeout)
    try:
        headers = {"Accept": "application/json"}
        data = None
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        conn.request(method, url, body=data, headers=headers)
        r = conn.getresponse()
        raw = r.read(BODY_MOST + 1)
    except (OSError, http.client.HTTPException) as e:
        raise EngineError(0, "unreachable", "连不上数字人引擎（%s）。" % type(e).__name__) from e
    finally:
        conn.close()
    if len(raw) > BODY_MOST:
        raise EngineError(r.status, "too_big", "数字人引擎的回答太长了。")
    try:
        return r.status, (json.loads(raw.decode("utf-8")) if raw else None)
    except ValueError:
        return r.status, None


class Engine:
    """The management routes the page and the tools use."""

    def __init__(self, socket_path, timeout=TIMEOUT):
        self.socket_path = socket_path
        self.timeout = timeout

    def _call(self, method, url, body=None, timeout=None):
        status, doc = request(self.socket_path, method, url, body, timeout or self.timeout)
        if 200 <= status < 300:
            return doc if doc is not None else {}
        doc = doc if isinstance(doc, dict) else {}
        raise EngineError(status, str(doc.get("error") or "http_%d" % status),
                          str(doc.get("message") or "数字人引擎回答了错误（HTTP %d）。" % status))

    def health(self, timeout=None):
        return self._call("GET", "/health", timeout=timeout)

    def status(self):
        try:
            return self._call("GET", "/status")
        except EngineError as e:
            if e.status == 404:  # an engine without /status: its health is the status
                return self._call("GET", "/health")
            raise

    def library(self, versions=False):
        """GET /packs: {"packs": [entry, ...], "pack_path": bool}. pack_path is True while the pack_path setting is
        in force: calls use that directory and the engine refuses to switch the active pack (409 pack_path_set)."""
        doc = self._call("GET", "/packs" + ("?" + urlencode({"versions": "1"}) if versions else ""))
        doc = doc if isinstance(doc, dict) else {}
        packs = doc.get("packs")
        return {"packs": packs if isinstance(packs, list) else [], "pack_path": doc.get("pack_path") is True}

    def packs(self, versions=False):
        return self.library(versions)["packs"]

    def pack(self, pack_id):
        return self._call("GET", "/packs/" + quote(pack_id, safe=""))

    def activate(self, pack_id, version=None, when="next_call"):
        body = {"pack": pack_id, "when": when}
        if version is not None:
            body["version"] = version
        return self._call("PUT", "/active", body, timeout=30)

    def delete(self, pack_id, version=None):
        url = "/packs/" + quote(pack_id, safe="")
        if version is not None:
            url += "/versions/%d" % int(version)
        return self._call("DELETE", url, timeout=30)
