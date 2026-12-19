"""Commands other extensions contribute: the table, matching and its priority, the call through the hub, the answer
and where it is posted, and that an answer never sets anything off again.
Run them: python3 -m unittest discover -s tests, in extensions/larkx."""
import http.server
import io
import json
import os
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src"))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from test_agent import ChannelHub  # noqa: E402
from test_connector import ME, Backend, message  # noqa: E402

from larkx_persona import extension_commands as ec, main, messaging  # noqa: E402
from larkx_persona.command_routes import normalize_command_threads  # noqa: E402
from larkx_persona.connector import AGENT_SUFFIX, Connector  # noqa: E402
from larkx_persona.extension_commands import (DUPLICATE, FAILED, INVALID, NO_HUB, RESERVED, SHADOWS, Commands,  # noqa: E402
                                              answer, build, valid_path)
from larkx_persona.hooks import Hooks  # noqa: E402
from larkx_persona.main import Plugin  # noqa: E402
from larkx_persona.real import SendRejectedError, normalize  # noqa: E402
from larkx_persona.routes import load_route_config  # noqa: E402
from larkx_persona.store import Store  # noqa: E402
from larkx_persona.wire import Peer, RpcError  # noqa: E402

HUB = "http://127.0.0.1:18660"
TOKEN = "pext_synthetic"


def item(extension, command, path="/command", item_id=None, **extra):
    out = {"id": item_id or command.strip("/").lower(), "command": command, "path": path}
    out.update(extra)
    return {"extension": extension, "item": out}


def contributions(*items):
    return {"commands": list(items)}


class Poster:
    """Stands in for the POST through the hub: records each call and gives the next answer (an exception is raised)."""

    def __init__(self, *answers):
        self.answers = list(answers) or [(200, "text/plain; charset=utf-8", "晴".encode("utf-8"), False)]
        self.calls = []
        self.called = threading.Event()

    def __call__(self, url, body, headers, timeout, direct):
        self.calls.append({"url": url, "payload": json.loads(body.decode("utf-8")), "headers": headers,
                           "timeout": timeout, "direct": direct})
        self.called.set()
        got = self.answers.pop(0) if len(self.answers) > 1 else self.answers[0]
        if isinstance(got, Exception):
            raise got
        return got


def commands(*items, poster=None, reserved=(), shadowed=(), url=HUB, token=TOKEN, log=None):
    c = Commands(reserved, shadowed, url, token, log=log, post=poster or Poster(), scopes=[ec.SCOPE])
    c.update(contributions(*items))
    return c


class TableTest(unittest.TestCase):
    def test_the_table_keeps_the_hubs_order(self):
        entries, problems = build(contributions(item("weather-ext", "/Weather", "/api/weather"),
                                                item("status-ext", "/status-check", "/check", description="看看")))
        self.assertEqual([(e.command, e.extension, e.item, e.path) for e in entries],
                         [("/weather", "weather-ext", "weather", "/api/weather"),
                          ("/status-check", "status-ext", "status-check", "/check")])
        self.assertEqual(problems, ())

    def test_the_first_claim_wins(self):
        entries, problems = build(contributions(item("a-ext", "/weather"), item("b-ext", "/WEATHER", item_id="w2")))
        self.assertEqual([e.extension for e in entries], ["a-ext"])
        self.assertEqual(problems, (DUPLICATE % {"extension": "b-ext", "command": "/weather", "first": "a-ext"},))

    def test_reserved_commands_are_never_taken(self):
        entries, problems = build(contributions(item("x", "/agent"), item("x", "/Ask", item_id="a"),
                                                item("x", "/todo", item_id="t"), item("x", "/weather")),
                                  reserved=("/agent", "/ask", "/TODO"))
        self.assertEqual([e.command for e in entries], ["/weather"])
        self.assertEqual(problems, tuple(RESERVED % {"extension": "x", "command": c} for c in ("/agent", "/ask", "/todo")))
        # /agent is reserved by Commands itself, whatever the caller passes.
        self.assertEqual([e.command for e in commands(item("x", "/agent"), reserved=()).entries], [])

    def test_a_command_the_user_routes_to_the_assistant_is_taken_with_a_warning(self):
        lines = []
        c = commands(item("x", "/weather"), shadowed=("/Weather",), log=lines.append)
        self.assertEqual([e.command for e in c.entries], ["/weather"])
        self.assertEqual(c.problems, ())
        self.assertEqual(lines, [])
        self.assertEqual(c.guide, [SHADOWS % {"command": "/weather", "extension": "x"}])

    def test_items_that_do_not_check_out_are_left_out(self):
        bad = [
            item("x", "weather"), item("x", "/"), item("x", "/a b"), item("x", "/" + "w" * 40),
            item("x", "/w", path=""), item("x", "/w", path="api"), item("x", "/w", path="//host/x"),
            item("x", "/w", path="http://host/x"), item("x", "/w", path="/a/../b"), item("x", "/w", path="/a/.."),
            item("x", "/w", path="/-/status"), item("x", "/w", path="/-"), item("x", "/w", path="/a/-/b"),
            item("x", "/w", path="/a/./b"), item("x", "/w", path="/a?b=1"), item("x", "/w", path="/a%2e%2e"),
            item("x", "/w", path="/" + "a" * 200), item("x", "/w", item_id="Bad Id"),
            item("x", "/w", description="d" * 201), item("x", "/w", description=3),
        ]
        entries, problems = build(contributions(*bad))
        self.assertEqual(entries, ())
        self.assertEqual(len(problems), len(bad))
        self.assertEqual(problems[0], INVALID % {"extension": "x", "id": "weather"})
        # Not even a line for what is not a contribution at all.
        self.assertEqual(build({"commands": [3, {"extension": "Bad/Ext", "item": {}}, {"extension": "x"}]}),
                         ((), (INVALID % {"extension": "x", "id": "?"},)))
        for value in (None, [], {}, {"other": [item("x", "/w")]}, {"commands": {"x": 1}}):
            self.assertEqual(build(value), ((), ()))

    def test_paths(self):
        for ok in ("/", "/command", "/api/v1/weather_now", "/a.b/c~d/", "/" + "a" * 199):
            self.assertTrue(valid_path(ok), ok)
        for bad in (None, 3, "", "/a//b", "/..", "/x/-", "/-x/../y", "/a\n"):
            self.assertFalse(valid_path(bad), bad)
        self.assertTrue(valid_path("/x-y/-z"))

    def test_a_change_replaces_the_whole_table(self):
        c = commands(item("a-ext", "/weather"), item("b-ext", "/weather", item_id="w2"))
        self.assertEqual(len(c.problems), 1)
        c.update(contributions(item("b-ext", "/weather", item_id="w2")))
        self.assertEqual([e.extension for e in c.entries], ["b-ext"])
        self.assertEqual(c.problems, ())
        c.update({})
        self.assertEqual((c.entries, c.enabled), ((), False))

    def test_without_the_hubs_address_and_token_nothing_is_on_and_the_status_says_why(self):
        for url, token in (("", TOKEN), (HUB, ""), ("ftp://127.0.0.1", TOKEN), ("http://u:p@127.0.0.1:1", TOKEN),
                           ("http://127.0.0.1:99999", TOKEN), (None, None), (3, 3)):
            c = commands(item("x", "/weather"), url=url, token=token)
            self.assertFalse(c.enabled, (url, token))
            self.assertEqual(c.guide, [NO_HUB])
        self.assertTrue(commands(item("x", "/weather")).enabled)
        self.assertEqual(commands(item("x", "/weather")).guide, [])
        # Nothing contributed: nothing to say.
        self.assertEqual(commands(url="").guide, [])
        self.assertEqual(commands(item("x", "/w"), url="http://hub.persona.internal/").hub_url, "http://hub.persona.internal")

    def test_matching_is_the_same_rule_as_agent(self):
        c = commands(item("x", "/weather"), item("y", "/weather-now"))
        entry, request, raw = c.match("  /WEATHER：北京 明天 ")
        self.assertEqual((entry.extension, request, raw), ("x", "北京 明天", "/WEATHER：北京 明天"))
        self.assertEqual(c.match("/weather-now")[0].extension, "y")
        self.assertEqual(c.match("/weather\n第二行")[1], "第二行")
        for text in ("/weathers", "看 /weather", "", None):
            self.assertIsNone(c.match(text), text)


class AnswerTest(unittest.TestCase):
    def test_what_an_answer_means(self):
        cases = [
            ((200, "text/plain; charset=utf-8", "晴，25°C\n".encode("utf-8"), False), ("reply", "晴，25°C")),
            ((201, "text/plain", b"ok", False), ("reply", "ok")),
            ((200, "application/json", json.dumps({"text": " 多云 "}).encode("utf-8"), False), ("reply", "多云")),
            ((200, "application/json; charset=utf-8", b'{"text": "x", "extra": 1}', False), ("reply", "x")),
            ((204, "", b"", False), ("skip", "")),
            ((204, "text/plain", b"ignored", False), ("skip", "")),
            ((200, "text/plain", b"", False), ("skip", "")),
            ((200, "text/plain", b"  \n", False), ("skip", "")),
            ((200, "application/json", b'{"skip": true}', False), ("skip", "")),
            ((200, "application/json", b'{"skip": true, "text": "x"}', False), ("skip", "")),
            ((200, "application/json", b'{"text": ""}', False), ("skip", "")),
            ((200, "application/json", b"{}", False), ("error", "bad answer")),
            ((200, "application/json", b'{"skip": "yes"}', False), ("error", "bad answer")),
            ((200, "application/json", b'["x"]', False), ("error", "bad answer")),
            ((200, "application/json", b'{"text": 3}', False), ("error", "bad answer")),
            ((200, "application/json", b"not json", False), ("error", "bad answer")),
            ((200, "text/plain", b"\xff\xfe", False), ("error", "bad answer")),
            ((200, "application/json", br'{"text":"\ud800"}', False), ("error", "bad answer")),
            ((200, "text/plain", b"bad\0text", False), ("error", "bad answer")),
            ((200, "text/html", b"<p>x</p>", False), ("error", "bad answer")),
            ((200, "", b"x", False), ("error", "bad answer")),
            ((200, "text/plain", b"x", True), ("error", "answer too large")),
            ((302, "", b"", False), ("error", "HTTP 302")),
            ((403, "application/json", b'{"text": "secret"}', False), ("error", "HTTP 403")),
            ((500, "text/plain", b"stack trace", False), ("error", "HTTP 500")),
        ]
        for got, want in cases:
            with self.subTest(got=got):
                self.assertEqual(answer(*got), want)

    def test_a_long_reply_is_cut(self):
        kind, text = answer(200, "text/plain", ("字" * 5000).encode("utf-8"), False)
        self.assertEqual((kind, len(text)), ("reply", ec.REPLY_MOST))


class CallTest(unittest.TestCase):
    PAYLOAD = {"command": "/weather", "text": "北京", "raw_text": "/weather 北京", "message_id": "m1", "chat_kind": "group"}

    def test_the_request_through_the_hub(self):
        poster, lines = Poster(), []
        c = commands(item("weather-ext", "/weather", "/api/weather"), poster=poster, url=HUB + "/", log=lines.append)
        self.assertEqual(c.call(c.entries[0], self.PAYLOAD), ("reply", "晴"))
        call = poster.calls[0]
        self.assertEqual(call["url"], HUB + "/api/v1/extensions/weather-ext/api/weather")
        self.assertEqual(call["payload"], self.PAYLOAD)
        self.assertEqual(call["headers"]["Authorization"], "Bearer " + TOKEN)
        self.assertEqual(call["headers"]["Content-Type"], "application/json; charset=utf-8")
        self.assertEqual(call["timeout"], ec.TIMEOUT_SECONDS)
        self.assertTrue(call["direct"], "the hub's loopback is reached without a proxy")
        self.assertEqual(lines, ["extension command /weather answered"])

    def test_the_sandboxs_hub_goes_through_the_proxy(self):
        poster = Poster()
        c = commands(item("x", "/weather"), poster=poster, url="http://hub.persona.internal")
        c.call(c.entries[0], self.PAYLOAD)
        self.assertEqual(poster.calls[0]["url"], "http://hub.persona.internal/api/v1/extensions/x/command")
        self.assertFalse(poster.calls[0]["direct"])

    def test_the_log_says_the_command_and_the_outcome_only(self):
        for got, want in (((204, "", b"", False), "extension command /weather had no answer"),
                          ((500, "text/plain", b"trace " + TOKEN.encode(), False), "extension command /weather failed (HTTP 500)"),
                          (ConnectionRefusedError("127.0.0.1:18660"), "extension command /weather failed (ConnectionRefusedError)")):
            lines = []
            c = commands(item("x", "/weather"), poster=Poster(got), log=lines.append)
            kind, _ = c.call(c.entries[0], self.PAYLOAD)
            self.assertEqual(lines, [want])
            self.assertNotIn(TOKEN, lines[0])
            self.assertNotIn("北京", lines[0])
            self.assertNotIn("127.0.0.1", lines[0])
            self.assertIn(kind, ("skip", "error"))

    def test_a_slow_extension_times_out(self):
        release = threading.Event()
        self.addCleanup(release.set)

        def slow(*args):
            release.wait(5)
            return 200, "text/plain", b"late", False

        saved = ec.TIMEOUT_SECONDS
        ec.TIMEOUT_SECONDS = 0.2
        self.addCleanup(setattr, ec, "TIMEOUT_SECONDS", saved)
        lines = []
        c = commands(item("x", "/weather"), poster=slow, log=lines.append)
        started = time.monotonic()
        self.assertEqual(c.call(c.entries[0], self.PAYLOAD), ("error", "timeout"))
        self.assertLess(time.monotonic() - started, 2)
        self.assertEqual(lines, ["extension command /weather failed (timeout)"])


class Receiver(http.server.BaseHTTPRequestHandler):
    got = []
    answer = (200, "text/plain; charset=utf-8", b"ok")

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        Receiver.got.append((self.path, dict(self.headers), body))
        status, kind, data = Receiver.answer
        self.send_response(status)
        if kind:
            self.send_header("Content-Type", kind)
        if status == 302:
            self.send_header("Location", "/elsewhere")
        self.send_header("Content-Length", str(getattr(self.server, "length", len(data))))
        self.end_headers()
        if getattr(self.server, "stream", False):
            try:
                for _ in range(200):
                    self.wfile.write(b"x")
                    self.server.started.set()
                    if self.server.stop.wait(0.02):
                        break
            except OSError:
                self.server.disconnected.set()
        else:
            self.wfile.write(data)

    def log_message(self, *args):
        pass


class HttpTest(unittest.TestCase):
    """post_json against a real local server standing in for the hub."""

    def setUp(self):
        Receiver.got = []
        self.server = http.server.HTTPServer(("127.0.0.1", 0), Receiver)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.hub = "http://127.0.0.1:%d" % self.server.server_address[1]
        # A proxy in the environment must not matter: the hub's loopback goes direct, so the token never passes it.
        saved = {k: os.environ.pop(k) for k in list(os.environ) if k.lower() in ("http_proxy", "https_proxy", "all_proxy")}
        self.addCleanup(os.environ.update, saved)
        self.addCleanup(os.environ.pop, "HTTP_PROXY", None)
        os.environ["HTTP_PROXY"] = "http://127.0.0.1:9"

    def call(self, status, kind, data):
        Receiver.answer = (status, kind, data)
        c = Commands((), (), self.hub, TOKEN, scopes=[ec.SCOPE])
        c.update(contributions(item("weather-ext", "/weather", "/api/weather")))
        return c.call(c.entries[0], CallTest.PAYLOAD)

    def test_a_whole_call(self):
        self.assertEqual(self.call(200, "application/json", '{"text": "晴"}'.encode("utf-8")), ("reply", "晴"))
        path, headers, body = Receiver.got[0]
        self.assertEqual(path, "/api/v1/extensions/weather-ext/api/weather")
        self.assertEqual(headers["Authorization"], "Bearer " + TOKEN)
        self.assertTrue(headers["Content-Type"].startswith("application/json"))
        self.assertEqual(json.loads(body.decode("utf-8")), CallTest.PAYLOAD)

    def test_answers(self):
        self.assertEqual(self.call(200, "text/plain; charset=utf-8", "多云".encode("utf-8")), ("reply", "多云"))
        self.assertEqual(self.call(204, "", b""), ("skip", ""))
        self.assertEqual(self.call(404, "text/plain", b"no"), ("error", "HTTP 404"))
        self.assertEqual(self.call(200, "text/plain", b"x" * (ec.ANSWER_MOST + 1)), ("error", "answer too large"))
        self.assertEqual(self.call(200, "text/plain", b"x" * ec.ANSWER_MOST)[0], "reply")

    def test_truncated_response_is_a_failure(self):
        self.server.length = 100
        self.assertEqual(self.call(200, "text/plain", b"partial")[0], "error")

    def test_streaming_response_is_disconnected_at_the_deadline(self):
        self.server.stream = True
        self.server.length = 200
        self.server.started = threading.Event()
        self.server.stop = threading.Event()
        self.server.disconnected = threading.Event()
        self.addCleanup(self.server.stop.set)
        with mock.patch.object(ec, "TIMEOUT_SECONDS", 0.3):
            self.assertEqual(self.call(200, "text/plain", b""), ("error", "timeout"))
        self.assertTrue(self.server.started.is_set())
        self.assertTrue(self.server.disconnected.wait(1))
        for worker in threading.enumerate():
            if worker.name == "larkx-command-call":
                worker.join(1)
                self.assertFalse(worker.is_alive())

    def test_late_dns_cannot_start_a_post(self):
        release = threading.Event()
        entered = threading.Event()
        lookup = ec.socket.getaddrinfo
        workers = []

        def delayed(*args, **kwargs):
            workers.append(threading.current_thread())
            entered.set()
            release.wait(3)
            return lookup(*args, **kwargs)

        with mock.patch.object(ec.socket, "getaddrinfo", delayed), mock.patch.object(ec, "TIMEOUT_SECONDS", 0.3):
            self.assertEqual(self.call(200, "text/plain", b"late"), ("error", "timeout"))
            release.set()
            self.assertTrue(entered.is_set())
            workers[0].join(1)
            self.assertFalse(workers[0].is_alive())
        self.assertFalse(Receiver.got)

    def test_a_redirect_is_not_followed(self):
        self.assertEqual(self.call(302, "", b""), ("error", "HTTP 302"))
        self.assertEqual([p for p, _, _ in Receiver.got], ["/api/v1/extensions/weather-ext/api/weather"])


class ReplyBackend(Backend):
    """The test backend, with the plain-text reply the connector posts answers with."""

    def __init__(self):
        super().__init__()
        self.replies = []
        self.replied = threading.Event()
        self.while_sending = None

    def send(self, chat, text, root, mentions=(), reply_in_thread=True, *, plain_reply_to=None):
        if plain_reply_to is None:
            return super().send(chat, text, root, mentions, reply_in_thread)
        self.replies.append({"chat": chat, "text": text, "root": root, "parent": plain_reply_to,
                             "reply_in_thread": reply_in_thread})
        if self.while_sending is not None:
            self.while_sending(chat, text)
        self.replied.set()
        return self.send_result


class ConnectorTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.backend = ReplyBackend()
        self.hub = ChannelHub()
        self.store = Store(os.path.join(self.dir.name, "x.db"))
        self.c = Connector(self.backend, self.store, self.hub)
        self.poster = Poster()
        self.c.commands = commands(item("weather-ext", "/weather", "/api/weather"), poster=self.poster)
        self.c._ready.set()
        self.backend.poll = "done"
        self.assertTrue(self.c.login_step({"step": "scan"})["done"])
        self.addCleanup(self.c.close)
        self.assertTrue(self.backend.linked_done.wait(2))
        self.workers = []

        def track(*args, **kwargs):
            worker = threading.Thread(*args, **kwargs)
            self.workers.append(worker)
            return worker

        for module in ("connector", "hooks"):
            patch = mock.patch("larkx_persona." + module + ".threading", wraps=threading)
            patch.start().Thread.side_effect = track
            self.addCleanup(patch.stop)
        self.addCleanup(self.drain)

    def drain(self):
        # A reply can itself release deferred messages. Join their workers too.
        while self.workers:
            worker = self.workers.pop(0)
            worker.join(3)
            self.assertFalse(worker.is_alive(), worker.name)

    def reply(self):
        self.drain()
        self.assertTrue(self.backend.replied.wait(2), "nothing was posted")
        return self.backend.replies[-1]

    def nothing(self):
        self.drain()
        self.assertEqual(self.poster.calls, [])
        self.assertEqual(self.backend.replies, [])
        self.assertEqual(self.hub.received, [])

    def test_my_live_command_goes_to_the_extension_and_its_answer_back_under_it(self):
        self.c._on_live(message("m1", "g1", 1, kind="group", sender=ME, text="/weather 北京"))
        got = self.reply()
        self.assertEqual(self.poster.calls[0]["payload"], {"command": "/weather", "text": "北京", "raw_text": "/weather 北京",
                                                           "message_id": "m1", "chat_kind": "group"})
        # A plain reply quoting the command in the chat: no thread, no AI-answer mark, no reactions.
        self.assertEqual(got, {"chat": "g1", "text": "晴", "root": "m1", "parent": "m1", "reply_in_thread": False})
        self.assertNotIn(AGENT_SUFFIX, got["text"])
        self.assertEqual(self.backend.reactions, [])
        self.assertEqual(self.hub.received, [])
        self.assertEqual(self.backend.sent, [])

    def test_in_a_topic_the_answer_stays_in_it(self):
        self.c._on_live(message("m2", "g1", -2, kind="group", sender=ME, text="/weather", root="r1", parent="r1",
                                in_topic=True))
        got = self.reply()
        self.assertEqual(self.poster.calls[0]["payload"]["chat_kind"], "topic")
        self.assertEqual(self.poster.calls[0]["payload"]["text"], "")
        self.assertEqual((got["root"], got["parent"], got["reply_in_thread"]), ("r1", "m2", True))

    def test_a_direct_chat_is_p2p(self):
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.reply()
        self.assertEqual(self.poster.calls[0]["payload"]["chat_kind"], "p2p")

    def test_rich_text_with_a_title(self):
        self.c._on_live(message("m1", "d1", 1, sender=ME, msg_type="POST", text="[富文本] 标题\n/weather 北京\n明天"))
        self.reply()
        payload = self.poster.calls[0]["payload"]
        self.assertEqual((payload["text"], payload["raw_text"]), ("北京\n明天", "/weather 北京\n明天"))

    def test_no_answer_posts_nothing(self):
        self.poster.answers = [(204, "", b"", False)]
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.assertTrue(self.poster.called.wait(2))
        self.drain()
        self.assertEqual(self.backend.replies, [])
        self.assertEqual(self.hub.received, [])

    def test_a_failed_call_posts_a_neutral_line(self):
        self.poster.answers = [(500, "text/plain", ("trace " + TOKEN + " " + HUB).encode(), False)]
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        got = self.reply()
        self.assertEqual(got["text"], FAILED % "/weather")
        for leak in (TOKEN, HUB, "500", "trace", "http"):
            self.assertNotIn(leak, got["text"])

    def test_excess_call_fails_without_a_post(self):
        started, release = threading.Event(), threading.Event()

        def blocked(*args):
            started.set()
            release.wait(3)
            return 204, "", b"", False

        with mock.patch.object(ec, "MAX_CALLS", 1):
            self.c.commands = commands(item("x", "/weather"), poster=blocked)
        try:
            self.c._on_live(message("busy", "d1", 1, sender=ME, text="/weather"))
            self.assertTrue(started.wait(1))
            self.c._on_live(message("excess", "d1", 2, sender=ME, text="/weather"))
            self.assertTrue(self.backend.replied.wait(1))
            self.assertEqual(self.backend.replies[0]["text"], FAILED % "/weather")
            self.assertEqual(self.backend.replies[0]["parent"], "excess")
        finally:
            release.set()
        self.drain()
        self.assertEqual(len(self.backend.replies), 1)

    def test_what_never_goes_to_the_extension(self):
        self.c._on_live(message("m1", "d1", 1, sender="u_a", text="/weather 帮我查"))
        self.c._on_live(message("m2", "d1", 2, sender=ME, text="/weather 旧的", at=time.time() - 3600))
        self.c._on_live(message("m3", "d1", 3, sender=ME, text="/weather 好的\n\n" + AGENT_SUFFIX))
        self.c._on_live(message("m4", "d1", 4, sender=ME, text="/weathers 不是"))
        self.c._on_live(message("m5", "d1", 5, sender=ME, text="[图片]", msg_type="IMAGE"))
        self.c.on_message(message("m6", "d1", 6, sender=ME, text="/weather 拉取的历史"))
        self.nothing()

    def test_each_message_goes_once(self):
        m = message("m1", "d1", 1, sender=ME, text="/weather")
        self.c._on_live(m)
        self.reply()
        self.c._on_live(m)
        self.assertTrue(self.c._maybe_contributed(m))
        # Another program on the same data (a restart) does not call it again either.
        other = Connector(self.backend, self.store, self.hub)
        other.commands = self.c.commands
        other._account_id = ME
        self.assertTrue(other._maybe_contributed(m))
        self.drain()
        self.assertEqual(len(self.poster.calls), 1)
        self.assertEqual(len(self.backend.replies), 1)

    def test_a_command_message_is_not_answered_as_agent(self):
        text = "/weather @我的账号 北京"
        m = message("m1", "d1", 1, sender=ME, text=text)
        m["mentions"] = [{"id": ME, "start": text.index("@"), "end": text.index("@") + 5, "label": "@我的账号"}]
        self.c._on_live(m)
        self.reply()
        self.assertEqual(self.hub.received, [])
        with self.assertRaises(RpcError):
            self.c.channel_send({"ref": "r1", "text": "答复", "reply_to": "m1"})
        self.assertEqual(self.backend.sent, [])

    def test_the_users_hooks_come_first(self):
        hook_calls = []
        self.c.hooks = Hooks(("/weather",), "https://hooks.example.com/x", post=lambda *a: hook_calls.append(a) or 200,
                             sleep=lambda s: None)
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather 北京"))
        self.drain()
        self.assertEqual(len(hook_calls), 1)
        self.assertEqual(self.poster.calls, [])

    def configure_routes(self, **config):
        with open(os.path.join(self.dir.name, "routes.json"), "w", encoding="utf-8") as f:
            json.dump(config, f)
        routes, self.c.chat_filters = load_route_config(self.dir.name, "/agent")
        if routes:
            self.c.configure_routes(routes)

    def test_a_direct_route_wins_even_if_the_command_table_already_contains_it(self):
        self.configure_routes(routes=[{"prefix": "/Weather", "direct": True, "session_mode": "scoped"}])
        self.c._on_live(message("m1", "g1", 1, kind="group", sender=ME, text="/weather tomorrow"))
        self.assertTrue(self.hub.got.wait(2))
        self.assertEqual(self.hub.received[0]["message"]["thread"], "route:weather:g1:m1")
        self.assertEqual(self.poster.calls, [])

    def test_route_filters_block_contributions_without_falling_through_to_a_self_mention(self):
        allow = {"mode": "allowlist", "chat_ids": ["team"]}
        deny = {"mode": "denylist", "chat_ids": ["team"]}
        self.configure_routes(group_chat_filters={"routes": allow, "agent": deny},
                              dm_chat_filters={"routes": deny, "agent": allow})
        text = "/weather @me"
        with mock.patch.object(self.store, "claim_send") as claim, \
                mock.patch("larkx_persona.connector.threading.Thread") as worker:
            for kind in ("group", "topic", "dm", "direct", "p2p"):
                chat = "other" if kind in ("group", "topic") else "team"
                m = message(kind, chat, 1, kind=kind, sender=ME, text=text)
                m["mentions"] = [{"id": ME, "start": text.index("@"), "end": len(text), "label": "@me"}]
                self.c._on_live(m)
            claim.assert_not_called()
            worker.assert_not_called()
        self.assertEqual(self.poster.calls, [])
        self.assertEqual(self.hub.received, [])
        self.assertEqual(self.backend.replies, [])
        self.assertEqual(self.backend.reactions, [])

        for kind, chat in (("group", "team"), ("dm", "other")):
            self.backend.replied.clear()
            self.c._on_live(message("ok-" + kind, chat, 2, kind=kind, sender=ME, text="/weather"))
            self.assertEqual(self.reply()["chat"], chat)
        self.assertEqual(len(self.poster.calls), 2)

    def test_route_acknowledgements_and_marked_answers_never_trigger_a_contribution(self):
        self.configure_routes(routes=[{"prefix": "/quick", "ack_text": "/weather", "suffix": "Signed"}])
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.c._on_live(message("m2", "d1", 2, sender=ME, text="/weather tomorrow\nSigned"))
        self.nothing()

    def test_contributed_commands_come_before_the_assistant(self):
        self.c.command_threads = normalize_command_threads(["/weather"], "/agent")
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather 北京"))
        self.reply()
        self.assertEqual(self.hub.received, [])
        # /agent still goes to the assistant, and so does a self-mention without a command.
        self.c._on_live(message("m2", "d1", 2, sender=ME, text="/agent 总结一下"))
        self.assertTrue(self.hub.got.wait(2))
        self.assertEqual(self.hub.received[0]["message"]["text"], "总结一下")
        self.assertEqual(len(self.poster.calls), 1)

    def test_commands_that_cannot_reach_the_hub_are_ordinary_messages(self):
        self.c.commands = commands(item("x", "/weather"), poster=self.poster, token="")
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather 北京"))
        self.nothing()
        self.assertIn(NO_HUB, self.c.status({}).get("guide") or [])

    def test_the_status_names_what_was_left_out(self):
        self.c.commands = commands(item("a-ext", "/weather"), item("b-ext", "/weather", item_id="w2"), poster=self.poster)
        self.assertIn(DUPLICATE % {"extension": "b-ext", "command": "/weather", "first": "a-ext"},
                      self.c.status({}).get("guide") or [])

    def test_an_answer_never_sets_anything_off(self):
        # The answer is posted as the user, with no AI-answer mark: the copy coming back over the long connection is
        # the user's own fresh message, whatever it says.
        hook_calls = []
        self.c.hooks = Hooks(("/todo",), "https://hooks.example.com/x", post=lambda *a: hook_calls.append(a) or 200,
                             sleep=lambda s: None)
        for n, text in enumerate(("/weather 再查一次", "/agent 做点什么", "/todo 记下")):
            with self.subTest(text=text):
                self.backend.replied.clear()
                self.poster.answers = [(200, "text/plain", text.encode("utf-8"), False)]
                self.backend.send_result = "echo%d" % n
                self.c._on_live(message("cmd%d" % n, "d1", 10 * n + 1, sender=ME, text="/weather"))
                got = self.reply()
                self.assertEqual(got["text"], text)
                self.c._on_live(message("echo%d" % n, "d1", 10 * n + 2, sender=ME, text=text, parent="cmd%d" % n))
                self.drain()
                self.assertEqual(len(self.poster.calls), n + 1)
                self.assertEqual(len(self.backend.replies), n + 1)
                self.assertEqual(self.hub.received, [])
                self.assertEqual(hook_calls, [])

    def test_an_answer_coming_back_before_the_send_returns_sets_nothing_off(self):
        def echo(chat, text):
            self.c._on_live(message("echo", chat, 2, sender=ME, text=text, parent="m1"))

        self.backend.send_result = "echo"
        self.backend.while_sending = echo
        self.poster.answers = [(200, "text/plain", b"/weather again", False)]
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.reply()
        self.assertEqual(len(self.poster.calls), 1)
        self.assertEqual(len(self.backend.replies), 1)
        self.assertEqual(self.hub.received, [])

    def test_missing_echo_leaves_identical_owner_command_alone(self):
        self.poster.answers = [(200, "text/plain", b"/weather again", False)]
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.reply()
        self.c._on_live(message("genuine", "d1", 2, sender=ME, text="/weather again", parent="m1"))
        self.drain()
        self.assertEqual([x["payload"]["message_id"] for x in self.poster.calls], ["m1", "genuine"])

    def test_owner_types_identical_text_before_early_echo(self):
        def interleave(chat, text):
            self.backend.while_sending = None
            for ident, parent in (("owner", ""), ("owner-reply", "m1"), ("echo", "m1")):
                self.c._on_live(message(ident, chat, 2, sender=ME, text=text, parent=parent))

        self.backend.send_result = "echo"
        self.backend.while_sending = interleave
        self.poster.answers = [(200, "text/plain", b"/weather again", False), (204, "", b"", False)]
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather"))
        self.drain()
        self.assertCountEqual([x["payload"]["message_id"] for x in self.poster.calls], ["m1", "owner", "owner-reply"])

    def test_restart_and_eviction_before_echo(self):
        self.poster.answers = [(200, "text/plain", b"/weather again", False)]
        for ident in ("before-restart", "before-eviction"):
            self.backend.send_result = ident
            self.c._on_live(message("cmd-" + ident, "d1", 1, sender=ME, text="/weather"))
            self.reply()
        for i in range(257):
            self.backend.send_result = str(i)
            self.c._channel_out("test:" + str(i), "d1", "other", None, account=ME)
        self.c._on_live(message("before-eviction", "d1", 2, sender=ME, text="/weather again"))
        self.c.close()
        other = Connector(self.backend, Store(os.path.join(self.dir.name, "x.db")), self.hub)
        self.addCleanup(other.close)
        other._account_id = ME
        other.commands = self.c.commands
        other._on_live(message("before-restart", "d1", 3, sender=ME, text="/weather again"))
        self.drain()
        self.assertEqual(len(self.poster.calls), 2)
        self.assertFalse(other.store.sent_message("before-restart", "different"))
        self.assertTrue(other.store.sent_message("before-restart", ME))

    def test_missing_and_future_creation_times_are_archived_but_inert(self):
        for n, created in enumerate((None, 0, "bad", "nan", time.time() + 120, time.time() - 601)):
            m = normalize({"msg_id": str(n + 1), "chat_id": "d1", "from_id": ME, "msg_type_name": "TEXT",
                           "content": "/weather", "create_time": created}, lambda *_: "")
            self.c._on_live(m)
            self.assertIsNotNone(self.store.message(m["id"]))
        self.nothing()
        self.c._on_live(message("skew", "d1", 1, sender=ME, text="/weather", at=time.time() + 5))
        self.reply()

    def test_missing_scope_preserves_assistant_commands(self):
        self.c.command_threads = normalize_command_threads(["/weather"], "/agent")
        self.c.commands.granted = False
        self.c._on_live(message("m1", "d1", 1, sender=ME, text="/weather tomorrow"))
        self.drain()
        self.assertEqual(len(self.hub.received), 1)
        self.assertFalse(self.poster.calls)
        self.assertIn(ec.NO_SCOPE, self.c.status({})["guide"])

    def test_definite_rejection_and_uncertain_send(self):
        self.backend.send_error = SendRejectedError()
        with self.assertRaises(RpcError):
            self.c.inbox_reply({"thread": "d1", "text": "/weather"})
        self.c._on_live(message("owner", "d1", 1, sender=ME, text="/weather"))
        self.reply()
        self.backend.send_error = TimeoutError()
        with self.assertRaises(RpcError):
            self.c.inbox_reply({"thread": "d1:parent", "text": "/weather"})
        self.c._on_live(message("possible", "d1", 2, sender=ME, text="/weather", parent="parent"))
        self.c._on_live(message("other", "d1", 3, sender=ME, text="/weather"))
        self.drain()
        self.assertEqual([x["payload"]["message_id"] for x in self.poster.calls], ["owner", "other"])

    def test_uncertain_echo_guard_expires_and_is_bounded(self):
        self.backend.send_error = TimeoutError()
        with mock.patch("larkx_persona.connector.ECHO_MOST", 2):
            for n in range(3):
                with self.assertRaises(RpcError):
                    self.c.inbox_reply({"thread": "d1", "text": "/weather %d" % n})
        self.assertEqual(len(self.c._uncertain), 2)
        self.backend.send_error = None
        with mock.patch("larkx_persona.connector.time.monotonic", return_value=time.monotonic() + 601):
            self.c._on_live(message("after", "d1", 1, sender=ME, text="/weather 2"))
        self.reply()
        self.assertFalse(self.c._uncertain)

    def test_confirmed_ids_guard_direct_routes_even_when_the_text_changes(self):
        self.configure_routes(routes=[{"prefix": "/quick", "direct": True}])
        self.c.inbox_reply({"thread": "d1", "text": "original"})
        self.c._on_live(message(self.backend.send_result, "d1", 1, sender=ME, text="/quick again"))
        self.nothing()

    def test_every_owner_send_guards_early_and_late_echoes(self):
        text, chat = "/weather again", "6001"
        self.backend.outbound_chat = lambda _: {"scope": "group"}
        outbound = {"channel": "larkx", "target": chat, "text": text}
        option = self.c.outbound_prepare(outbound)["options"][0]
        request = message("request", chat, 1, sender=ME, text="/agent hello")
        self.c.on_message(request)
        paths = {
            "inbox": lambda key: self.c.inbox_reply({"thread": chat, "client_id": key, "text": text}),
            "action": lambda key: self.c.actions_do({"name": "larkx_send", "request_id": key,
                                                     "args": {"chat": chat, "text": text}}),
            "dm": lambda key: self.c.actions_do({"name": "larkx_send_dm", "request_id": key,
                                                 "args": {"user": "person", "text": text}}),
            "channel": lambda key: self.c._channel_out(key, chat, text, "request", account=ME),
            "post": lambda key: self.c._channel_out(key, chat, "fallback", "request", account=ME,
                                                     render=lambda: {"post": {"content": [[{"tag": "text", "text": text}]]}}),
            "receipt": lambda key: self.c._receipt(key, chat, text, None, True, ME),
            "ack": lambda key: self.c._send_command_ack(dict(request, id=key), text),
            "api": lambda key: messaging.send(self.c, chat, {"client_id": key, "text": text, "reply_to": "request"}),
            "outbound": lambda key: self.c.outbound_send(dict(outbound, request_key=key,
                                                              resolved_target=chat, option_key=option["option_key"])),
        }
        for name, send in paths.items():
            for early in (True, False):
                key = name + ("-early" if early else "-late")
                echo = message("id-" + key, "c_person" if name == "dm" else chat, 2, sender=ME, text=text)

                def deliver(target, body, root, **options):
                    echo["parent"] = options.get("plain_reply_to") or root or ""
                    if early:
                        self.c._on_live(echo)
                    return echo["id"]

                method = "send_post" if name == "post" else "send"
                with self.subTest(key=key), mock.patch.object(self.backend, method, create=True, side_effect=deliver):
                    send(key)
                    self.assertTrue(self.store.sent_message(echo["id"], ME))
                    if not early:
                        self.c._on_live(echo)
                    self.drain()
                    self.assertFalse(self.poster.calls)
                    self.assertFalse(self.hub.received)


class PluginTest(unittest.TestCase):
    def setUp(self):
        self.got = {}
        got = self.got

        class Recorder:
            def __init__(self, *args, **kwargs):
                got["connector"] = self

            def start(self):
                pass

            def configure_routes(self, routes):
                self.routes = routes

        real = main.Connector
        main.Connector = Recorder
        self.addCleanup(setattr, main, "Connector", real)
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)

    def initialize(self, **params):
        plugin = Plugin({"id": "larkx", "version": "0", "contributes": {}}, lambda *_: None)
        plugin.initialize(dict({"protocol": main.PROTOCOL, "extension": {"data_dir": self.dir.name}}, **params))
        return plugin, self.got["connector"].commands

    def test_initialize_hands_the_hub_and_the_contributions_over(self):
        plugin, c = self.initialize(
            config={"agent_prefix": "/ask", "command_hooks": ["/todo"], "agent_command_threads": ["/work"]},
            hub={"url": HUB, "token": TOKEN, "scopes": ["extensions.call_contributors"]},
            contributions_to_me=contributions(item("x", "/weather"), item("x", "/ask", item_id="a"),
                                              item("x", "/todo", item_id="t"), item("x", "/agent", item_id="g"),
                                              item("x", "/work", item_id="w")))
        self.assertEqual((c.hub_url, c.hub_token, c.enabled), (HUB, TOKEN, True))
        self.assertEqual([e.command for e in c.entries], ["/weather", "/work"])
        self.assertEqual(c.problems, tuple(RESERVED % {"extension": "x", "command": x} for x in ("/ask", "/todo", "/agent")))
        self.assertIn(SHADOWS % {"command": "/work", "extension": "x"}, c.guide)
        plugin.event("extension.contributions_changed", {"contributions_to_me": contributions(item("y", "/status-check"))})
        self.assertEqual([(e.command, e.extension) for e in c.entries], [("/status-check", "y")])
        plugin.event("something.else", {"contributions_to_me": {}})
        self.assertEqual(len(c.entries), 1)
        plugin.event("extension.contributions_changed", {})
        self.assertEqual(c.entries, ())

    def test_all_route_prefixes_stay_reserved_across_contribution_changes(self):
        with open(os.path.join(self.dir.name, "routes.json"), "w", encoding="utf-8") as f:
            json.dump({"routes": [{"prefix": "/Quick", "direct": True},
                                  {"prefixes": ["/Weather", "/Forecast"]}]}, f)
        names = ("/quick", "/weather", "/forecast")
        items = contributions(*(item("x", name.upper()) for name in names))
        plugin, c = self.initialize(config={}, hub={"url": HUB, "token": TOKEN}, contributions_to_me=items)
        self.assertEqual(c.entries, ())
        self.assertEqual(c.guide, [RESERVED % {"command": name, "extension": "x"} for name in names])
        plugin.event(ec.CHANGED_EVENT, {"contributions_to_me": contributions(item("y", "/forecast"))})
        self.assertEqual(c.entries, ())
        self.assertEqual(c.guide, [RESERVED % {"command": "/forecast", "extension": "y"}])

    def test_a_change_that_comes_while_initialize_runs_is_kept(self):
        plugin = Plugin({"id": "larkx", "version": "0", "contributes": {}}, lambda *_: None)
        plugin.event("extension.contributions_changed", {"contributions_to_me": contributions(item("y", "/status-check"))})
        plugin.initialize({"protocol": main.PROTOCOL, "extension": {"data_dir": self.dir.name}, "config": {},
                           "hub": {"url": HUB, "token": TOKEN},
                           "contributions_to_me": contributions(item("x", "/weather"))})
        self.assertEqual([e.command for e in self.got["connector"].commands.entries], ["/status-check"])

    def test_environment_credentials_still_require_an_explicit_grant(self):
        os.environ.update({"PERSONA_HUB_URL": "http://hub.persona.internal", "PERSONA_HUB_TOKEN": TOKEN})
        self.addCleanup(os.environ.pop, "PERSONA_HUB_URL", None)
        self.addCleanup(os.environ.pop, "PERSONA_HUB_TOKEN", None)
        items = contributions(item("x", "/weather"))
        for info in ({}, {"scopes": []}, {"scopes": ["extensions.call:other"]}, {"scopes": ec.SCOPE}):
            _, c = self.initialize(config={}, hub=info, contributions_to_me=items)
            self.assertFalse(c.enabled)
            self.assertIn(ec.NO_SCOPE, c.guide)
        _, c = self.initialize(config={}, hub={"scopes": [ec.SCOPE]}, contributions_to_me=items)
        self.assertEqual((c.hub_url, c.hub_token, c.enabled), ("http://hub.persona.internal", TOKEN, True))

    def test_without_a_hub_token_nothing_is_on(self):
        for name in ("PERSONA_HUB_URL", "PERSONA_HUB_TOKEN"):
            saved = os.environ.pop(name, None)
            if saved is not None:
                self.addCleanup(os.environ.__setitem__, name, saved)
        _, c = self.initialize(config={}, hub={"build": 1}, contributions_to_me=contributions(item("x", "/weather")))
        self.assertFalse(c.enabled)
        _, c = self.initialize(config={})
        self.assertEqual((c.entries, c.enabled), ((), False))


class WireEventTest(unittest.TestCase):
    def test_events_reach_the_handler_in_order(self):
        lines = [json.dumps({"event": "extension.contributions_changed", "params": {"contributions_to_me": {"n": 1}}}),
                 json.dumps({"event": "bad", "params": {}}),
                 json.dumps({"event": "extension.contributions_changed", "params": {"contributions_to_me": {"n": 2}}}),
                 json.dumps({"event": "no-params"})]
        got = []

        def on_event(name, params):
            if name == "bad":
                raise ValueError("a bad event")
            got.append((name, params))

        Peer(io.StringIO("\n".join(lines) + "\n"), io.StringIO(), lambda m, p: {}, on_event).serve()
        self.assertEqual(got, [("extension.contributions_changed", {"contributions_to_me": {"n": 1}}),
                               ("extension.contributions_changed", {"contributions_to_me": {"n": 2}}),
                               ("no-params", {})])
        # Without a handler, events are dropped as before.
        Peer(io.StringIO(lines[0] + "\n"), io.StringIO(), lambda m, p: {}).serve()


class ManifestTest(unittest.TestCase):
    def test_the_manifest_exports_the_point_and_asks_for_the_call(self):
        with open(os.path.join(main.ROOT, "persona-extension.json"), encoding="utf-8") as f:
            manifest = json.load(f)
        points = manifest["exports"]["extension_points"]
        self.assertEqual([(p["id"], p["version"]) for p in points], [(ec.POINT, 1)])
        schema = points[0]["schema"]
        self.assertEqual(schema["required"], ["id", "command", "path"])
        props = schema["properties"]
        self.assertEqual(props["id"]["pattern"], "^" + ec.ITEM_ID.pattern + "$")
        self.assertEqual(props["command"]["pattern"], "^" + ec.COMMAND.pattern + "$")
        self.assertEqual(props["path"]["pattern"], "^" + ec.PATH.pattern + "$")
        self.assertEqual(props["path"]["maxLength"], 200)
        self.assertEqual(props["description"]["maxLength"], ec.DESCRIPTION_MOST)
        self.assertEqual(manifest["permissions"]["hub"], ["extensions.call_contributors"])


if __name__ == "__main__":
    unittest.main()
