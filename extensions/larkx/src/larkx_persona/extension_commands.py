"""Commands other extensions contribute (docs/extensions/larkx.md "Commands from other extensions"): an installed
extension lists "/x" under contributes["larkx.commands"], and the user's own fresh message starting with it goes to
that extension's own HTTP through the hub (POST /api/v1/extensions/<id><path>, with larkx's hub token), not to the
assistant and with no model call. The answer's text is posted back under the command. Nothing here reads Feishu: the
connector decides which message qualifies and where the answer goes."""
import json
import re
import socket
import threading
import time
import urllib.error
import urllib.request
from collections import namedtuple
from urllib.parse import urlsplit

from . import hooks

# The extension point larkx exports (persona-extension.json "exports"); the hub hands its contributions over by this id.
POINT = "commands"
SCOPE = "extensions.call_contributors"
CHANGED_EVENT = "extension.contributions_changed"
# The manifest's item schema says the same; the hub holds contributions to it, and this program checks them again.
ITEM_ID = re.compile(r"[a-z0-9][a-z0-9_-]{0,63}")
EXTENSION_ID = re.compile(r"[a-z0-9][a-z0-9_-]{0,31}")
COMMAND = hooks.COMMAND
PATH = re.compile(r"/[A-Za-z0-9._~/-]{0,199}")
DESCRIPTION_MOST = 200
# One call: this long in all, at most ANSWER_MOST bytes of answer, and at most REPLY_MOST characters posted back.
TIMEOUT_SECONDS = 20
MAX_CALLS = 4
ANSWER_MOST = 64 << 10
REPLY_MOST = 4000
USER_AGENT = "larkx-persona-extension-command"
# Always reserved, even when the owner changes the assistant prefix.
AGENT = "/agent"

# The status's lines (the connector's guide) and the line posted back when a call fails: no address, token or body.
NO_SCOPE = "其他扩展提供的命令没有生效：hub 未授予 larkx %s 权限。" % SCOPE
NO_HUB = "其他扩展提供的命令没有生效：hub 没有给 larkx 调用扩展的地址和凭据。"
INVALID = "扩展 %(extension)s 提供的命令（%(id)s）格式不对，没有生效。"
RESERVED = "扩展 %(extension)s 提供的 %(command)s 与 /agent、触发前缀、/命令 Hook 或 routes.json 中的命令重名，没有生效。"
DUPLICATE = "扩展 %(extension)s 提供的 %(command)s 已由扩展 %(first)s 提供，没有生效。"
SHADOWS = "%(command)s 现在由扩展 %(extension)s 处理，「自定义命令独立对话」里的同名命令不再交给助手。"
FAILED = "%s 没有成功，请稍后再试。"

Entry = namedtuple("Entry", "command extension item path")


def valid_path(path):
    """A path on the contributing extension's own HTTP: "/" and at most 200 characters of letters, digits and
    ._~-/, with no scheme or host ("//"), no ".." and no "/-/" (the hub's own routes under every extension)."""
    if not isinstance(path, str) or not PATH.fullmatch(path):
        return False
    return ".." not in path and "//" not in path and "/-/" not in path + "/" and "/./" not in path + "/"


def build(contributions, reserved=()):
    """The command table from contributions_to_me ({point: [{extension, item}]}), in the hub's order: (entries,
    problems). The first extension to claim a command keeps it; a later one, a reserved command or an item that does
    not check out is left out with a line saying so."""
    items = contributions.get(POINT) if isinstance(contributions, dict) else None
    reserved = {c.lower() for c in reserved if isinstance(c, str)}
    entries, taken, problems = [], {}, []
    for contribution in items if isinstance(items, list) else ():
        if not isinstance(contribution, dict):
            continue
        extension, item = contribution.get("extension"), contribution.get("item")
        if not isinstance(extension, str) or not EXTENSION_ID.fullmatch(extension):
            continue
        item_id = item.get("id") if isinstance(item, dict) else None
        command = item.get("command") if isinstance(item, dict) else None
        description = item.get("description", "") if isinstance(item, dict) else None
        if (not isinstance(item_id, str) or not ITEM_ID.fullmatch(item_id) or not isinstance(command, str)
                or not COMMAND.fullmatch(command) or not valid_path(item.get("path"))
                or not isinstance(description, str) or len(description) > DESCRIPTION_MOST):
            problems.append(INVALID % {"extension": extension, "id": item_id if isinstance(item_id, str) else "?"})
            continue
        command = command.lower()
        if command in reserved:
            problems.append(RESERVED % {"extension": extension, "command": command})
            continue
        if command in taken:
            problems.append(DUPLICATE % {"extension": extension, "command": command, "first": taken[command]})
            continue
        taken[command] = extension
        entries.append(Entry(command, extension, item_id, item["path"]))
    return tuple(entries), tuple(problems)


def answer(status, content_type, body, more):
    """What a call's answer means: ("reply", text), ("skip", "") for no reply (204, an empty body, {"skip": true} or a
    blank text), or ("error", outcome) where outcome names what went wrong without anything the answer said."""
    if status == 204:
        return "skip", ""
    if not 200 <= status < 300:
        return "error", "HTTP %d" % status
    if more:
        return "error", "answer too large"
    if not body:
        return "skip", ""
    kind = (content_type or "").split(";", 1)[0].strip().lower()
    try:
        text = body.decode("utf-8")
        if kind == "application/json":
            value = json.loads(text)
            if not isinstance(value, dict):
                return "error", "bad answer"
            if value.get("skip") is True:
                return "skip", ""
            text = value.get("text")
            if not isinstance(text, str):
                return "error", "bad answer"
        elif kind != "text/plain":
            return "error", "bad answer"
        if "\0" in text:
            return "error", "bad answer"
        text.encode("utf-8")  # JSON escapes may decode to an unpaired surrogate.
    except ValueError:  # not UTF-8, or not JSON
        return "error", "bad answer"
    text = text.strip()[:REPLY_MOST].rstrip()
    return ("reply", text) if text else ("skip", "")


class Commands:
    """The commands other extensions contribute and how to reach them. The table is replaced whole on each change, so
    the long connection's reader matches against one table without a lock."""

    def __init__(self, reserved=(), shadowed=(), hub_url="", hub_token="", log=None, post=None, *, scopes=None):
        # /agent is reserved even when a caller leaves it out.
        self.reserved = tuple(reserved) + (AGENT,)
        self.shadowed = {c.lower() for c in shadowed if isinstance(c, str)}
        self.granted = isinstance(scopes, list) and SCOPE in scopes
        self.hub_url = _hub_url(hub_url)
        self.hub_token = hub_token.strip() if isinstance(hub_token, str) else ""
        self.entries = ()
        self.problems = ()
        self._log = log or (lambda line: None)
        self._post = post
        self._slots = threading.BoundedSemaphore(MAX_CALLS)

    @property
    def enabled(self):
        return bool(self.granted and self.entries and self.hub_url and self.hub_token)

    @property
    def guide(self):
        """The lines for the connector's status: why commands are off, and each contribution left out."""
        lines = list(self.problems)
        if self.entries and not (self.hub_url and self.hub_token):
            lines.insert(0, NO_HUB)
        if self.entries and not self.granted:
            lines.insert(0, NO_SCOPE)
        if self.enabled:
            lines.extend(SHADOWS % {"command": e.command, "extension": e.extension}
                         for e in self.entries if e.command in self.shadowed)
        return lines

    def update(self, contributions):
        """Takes contributions_to_me, from initialize or extension.contributions_changed."""
        self.entries, self.problems = build(contributions, self.reserved)
        if self.problems:
            self._log("extension commands: %d in use, %d left out (see the status)"
                      % (len(self.entries) if self.enabled else 0, len(self.problems)))

    def match(self, text):
        """(entry, the request after the command, the text from the command on) for the command text starts with, or
        None; the same rule as /agent and the hooks, so "/weathers" is not "/weather"."""
        for entry in self.entries:
            request = hooks.command_request(text, entry.command)
            if request is not None:
                return entry, request, (text or "").strip()
        return None

    def call(self, entry, payload):
        """POSTs payload to entry's extension through the hub: ("reply", text), ("skip", "") or ("error", outcome). The
        log names the command and the outcome only, never the address, the token, the text or the answer."""
        url = "%s/api/v1/extensions/%s%s" % (self.hub_url, entry.extension, entry.path)
        body = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        headers = {"Authorization": "Bearer " + self.hub_token, "Content-Type": "application/json; charset=utf-8",
                   "Accept": "text/plain, application/json", "User-Agent": USER_AGENT}
        # The hub's own loopback address goes direct, so the token never passes a proxy; anything else (the sandbox's
        # hub.persona.internal) takes the proxy from the environment, which the hub's egress proxy answers.
        direct = hooks.is_loopback(urlsplit(self.hub_url).hostname or "")
        try:
            if not self.granted:
                kind, outcome = "error", "missing " + SCOPE
            elif not self._slots.acquire(blocking=False):
                kind, outcome = "error", "busy"
            else:
                kind, outcome = answer(*self._request(url, body, headers, direct))
        except TimeoutError:
            kind, outcome = "error", "timeout"
        except Exception as e:
            kind, outcome = "error", type(e).__name__
        command = entry.command
        if kind == "error":
            self._log("extension command %s failed (%s)" % (command, outcome))
            return kind, outcome
        self._log("extension command %s %s" % (command, "answered" if kind == "reply" else "had no answer"))
        return kind, outcome

    def _request(self, url, body, headers, direct):
        # Resolver calls cannot be interrupted portably. A timed-out worker retains its slot until
        # it exits, and cannot open a socket or send a request after cancellation.
        transport = _Transport(TIMEOUT_SECONDS)
        post = self._post or transport.post_json
        out = {}

        def run():
            try:
                out["value"] = post(url, body, headers, TIMEOUT_SECONDS, direct)
            except Exception as error:
                out["error"] = error
            finally:
                self._slots.release()

        worker = threading.Thread(target=run, name="larkx-command-call", daemon=True)
        try:
            worker.start()
        except Exception:
            self._slots.release()
            raise
        try:
            worker.join(max(0, transport.deadline - time.monotonic()))
            if worker.is_alive() or time.monotonic() >= transport.deadline:
                raise TimeoutError()
            if "error" in out:
                raise out["error"]
            return out["value"]
        finally:
            transport.close()


def _hub_url(value):
    """The hub's address without a trailing slash, or "" when it cannot be used: http(s), a host, no user info."""
    if not isinstance(value, str):
        return ""
    value = value.strip().rstrip("/")
    try:
        u = urlsplit(value)
        u.port  # noqa: B018 - raises ValueError for a port that is not a number in range
    except ValueError:
        return ""
    if u.scheme.lower() not in ("http", "https") or not u.hostname or u.username is not None or u.password is not None:
        return ""
    if u.query or u.fragment:
        return ""
    return value


class _Transport(urllib.request.HTTPSHandler, urllib.request.HTTPHandler):
    """One non-redirecting request. Keep a duplicate handle to interrupt TLS and buffered reads
    even after urllib has handed the socket to the response and closed the connection object."""

    def __init__(self, timeout):
        super().__init__()
        self.deadline = time.monotonic() + timeout
        self._lock = threading.Lock()
        self._socket = None
        self._closed = False

    def close(self):
        with self._lock:
            self._closed = True
            if self._socket is not None:
                try:
                    self._socket.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
                self._socket.close()

    def do_open(self, http_class, req, **kwargs):
        def connection(*args, **options):
            conn = http_class(*args, **options)
            conn._create_connection = self._connect
            return conn

        return super().do_open(connection, req, **kwargs)

    def _connect(self, address, timeout, source_address):
        # Check again after DNS and before each address. The duplicate shares shutdown with
        # the original socket even when HTTPS subsequently wraps it.
        last = OSError("no address")
        for family, kind, proto, _, target in socket.getaddrinfo(*address, type=socket.SOCK_STREAM):
            with self._lock:
                remaining = self.deadline - time.monotonic()
                if self._closed or remaining <= 0:
                    raise TimeoutError()
                sock = socket.socket(family, kind, proto)
                self._socket = sock.dup()
            try:
                sock.settimeout(remaining)
                sock.connect(target)
                with self._lock:
                    if self._closed or time.monotonic() >= self.deadline:
                        raise TimeoutError()
                return sock
            except OSError as error:
                last = error
                sock.close()
                with self._lock:
                    self._socket.close()
                    self._socket = None
        raise last

    def post_json(self, url, body, headers, timeout, direct):
        handlers = [self, hooks._NoRedirect]
        if direct:
            handlers.append(urllib.request.ProxyHandler({}))
        request = urllib.request.Request(url, data=body, headers=headers, method="POST")
        try:
            with urllib.request.build_opener(*handlers).open(request, timeout=timeout) as response:
                data = response.read(ANSWER_MOST + 1)
                length = response.headers.get("Content-Length")
                if length is not None and response.status != 204 and len(data) <= ANSWER_MOST:
                    if int(length) != len(data):
                        raise ValueError("incomplete answer")
                kind = response.headers.get("Content-Type") or ""
                return response.status, kind, data[:ANSWER_MOST], len(data) > ANSWER_MOST
        except urllib.error.HTTPError as error:
            error.close()
            return error.code, "", b"", False
