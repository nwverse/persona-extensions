"""Structured trusted-sender rules (agent_trusted_rules) for full /agent triggers in larkx.

All IDs and messages here are synthetic. Run from extensions/larkx:
python3 -I -B -m unittest discover -s tests
"""
import json
import os
import sys
import tempfile
import time
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src"))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from test_agent import ChannelHub  # noqa: E402
from test_connector import ME, Backend, message  # noqa: E402

from larkx_persona import main  # noqa: E402
from larkx_persona.agent_trusted import (  # noqa: E402
    DEFAULT_TRUSTED_PREFIX,
    MAX_AGENT_TRUSTED_RULES,
    classify_trusted_chat_kind,
    match_trusted_prefix,
    normalize_agent_trusted_rules,
)
from larkx_persona.command_routes import normalize_command_threads  # noqa: E402
from larkx_persona.connector import AGENT_EMPTY, AGENT_PREFIX, AGENT_SUFFIX, Connector  # noqa: E402
from larkx_persona.fixture import FixtureBackend  # noqa: E402
from larkx_persona.hooks import Hooks  # noqa: E402
from larkx_persona.main import Plugin  # noqa: E402
from larkx_persona.real import normalize  # noqa: E402
from larkx_persona.routes import load_route_config  # noqa: E402
from larkx_persona.store import Store  # noqa: E402
from larkx_persona.wire import RpcError  # noqa: E402

TRUSTED = "u_trusted_1"
TRUSTED_2 = "u_trusted_2"
OTHER = "u_other"
DM_CHAT = "c_dm_1"
DM_CHAT_2 = "c_dm_2"
GROUP_CHAT = "c_group_1"
GROUP_CHAT_2 = "c_group_2"
OWNER_LABEL = "@OwnerExample"
OTHER_LABEL = "@ColleagueExample"


def with_mentions(m, *pairs):
    """Attach exact structured AT spans (user_id, label) to message m."""
    text = m["text"]
    spans, cursor = [], 0
    for uid, label in pairs:
        start = text.index(label, cursor)
        cursor = start + len(label)
        spans.append({"id": uid, "start": start, "end": cursor, "label": label})
    m["mentions"] = spans
    return m


class TrustedRuleValidationTest(unittest.TestCase):
    def test_empty_and_none_return_empty_tuple(self):
        self.assertEqual(normalize_agent_trusted_rules(None), ())
        self.assertEqual(normalize_agent_trusted_rules([]), ())

    def test_valid_rules_across_all_scopes_and_prefix_formats(self):
        rules = normalize_agent_trusted_rules([
            {"sender_id": TRUSTED, "scope": "chat", "chat_id": GROUP_CHAT},
            {"sender_id": TRUSTED, "scope": "dm", "prefixes": "/agent, >>; !ai\n/ask", "allow_mention": True},
            {"sender_id": TRUSTED_2, "scope": "group", "prefixes": "/ops，/helpme；>>", "require_mention": True},
            {"sender_id": TRUSTED_2, "scope": "all", "prefixes": ["/agent", ">>"], "allow_mention": False, "require_mention": None},
        ])
        self.assertEqual(len(rules), 4)
        self.assertEqual(rules[0].prefixes, (DEFAULT_TRUSTED_PREFIX,))
        self.assertFalse(rules[0].allow_mention)
        self.assertFalse(rules[0].require_mention)
        self.assertEqual(rules[1].prefixes, ("/agent", ">>", "!ai", "/ask"))
        self.assertTrue(rules[1].allow_mention)
        self.assertFalse(rules[1].require_mention)
        self.assertEqual(rules[2].prefixes, ("/ops", "/helpme", ">>"))
        self.assertTrue(rules[2].require_mention)
        self.assertEqual(rules[3].prefixes, ("/agent", ">>"))
        self.assertFalse(rules[3].require_mention)

    def test_invalid_rule_shapes_and_fields_are_rejected(self):
        bad_cases = [
            "not-a-list",
            [123],
            [{"sender_id": TRUSTED, "scope": "dm", "extra": 1}],
            [{"sender_id": "", "scope": "dm"}],
            [{"sender_id": "bad id", "scope": "dm"}],
            [{"sender_id": "u_*", "scope": "dm"}],
            [{"sender_id": "u_" + "a" * 200, "scope": "dm"}],
            [{"sender_id": TRUSTED, "scope": "unknown"}],
            [{"sender_id": TRUSTED, "scope": "chat"}],
            [{"sender_id": TRUSTED, "scope": "chat", "chat_id": ""}],
            [{"sender_id": TRUSTED, "scope": "chat", "chat_id": "bad chat"}],
            [{"sender_id": TRUSTED, "scope": "dm", "chat_id": DM_CHAT}],
            [{"sender_id": TRUSTED, "scope": "group", "chat_id": GROUP_CHAT}],
            [{"sender_id": TRUSTED, "scope": "all", "chat_id": GROUP_CHAT}],
            [{"sender_id": TRUSTED, "scope": "dm", "allow_mention": "true"}],
            [{"sender_id": TRUSTED, "scope": "dm", "allow_mention": 1}],
            [{"sender_id": TRUSTED, "scope": "dm", "require_mention": "true"}],
            [{"sender_id": TRUSTED, "scope": "dm", "require_mention": 1}],
            [{"sender_id": TRUSTED, "scope": "all", "allow_mention": True, "require_mention": True}],
            [{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent", "require_mention": True},
             {"sender_id": TRUSTED, "scope": "all", "require_mention": True}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": 42}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "a"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "@agent"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "＠agent"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/a:b"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/stop"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/STOP"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/停止"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/停"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/help"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/new"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/main"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/status"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/agent, /AGENT"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": ["", "/agent"]}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "🤖 AI"}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "x" * 501}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": " ".join(f"/p{i}" for i in range(21))}],
            [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/agent"},
             {"sender_id": TRUSTED, "scope": "dm", "prefixes": "/AGENT"}],
            [{"sender_id": f"u_{i}", "scope": "dm"} for i in range(MAX_AGENT_TRUSTED_RULES + 1)],
        ]
        for case in bad_cases:
            with self.subTest(case=case):
                with self.assertRaises(ValueError):
                    normalize_agent_trusted_rules(case, suffix=AGENT_SUFFIX)

    def test_custom_reply_suffix_conflict_is_rejected(self):
        with self.assertRaises(ValueError):
            normalize_agent_trusted_rules(
                [{"sender_id": TRUSTED, "scope": "dm", "prefixes": "AI-BOT"}],
                suffix="AI-BOT reply",
            )

    def test_prefix_matching_boundaries(self):
        self.assertEqual(match_trusted_prefix("/agent summarize", "/agent"), "summarize")
        self.assertEqual(match_trusted_prefix("  /Agent：summarize", "/agent"), "summarize")
        self.assertEqual(match_trusted_prefix("/agent", "/agent"), "")
        self.assertIsNone(match_trusted_prefix("/agents list", "/agent"))
        self.assertEqual(match_trusted_prefix(">>帮我看看", ">>"), "帮我看看")
        self.assertEqual(match_trusted_prefix(">> : check", ">>"), "check")
        self.assertEqual(match_trusted_prefix(">>", ">>"), "")
        self.assertIsNone(match_trusted_prefix("hello >> later", ">>"))

    def test_classify_trusted_chat_kind_is_fail_closed(self):
        self.assertEqual(classify_trusted_chat_kind("dm", store_kind="dm"), ("dm", False))
        self.assertEqual(classify_trusted_chat_kind("group", store_kind="group"), ("group", False))
        self.assertEqual(classify_trusted_chat_kind("dm", store_kind="group"), ("", False))
        self.assertEqual(classify_trusted_chat_kind("group", info_kind="dm"), ("", False))
        self.assertEqual(classify_trusted_chat_kind("", store_kind="group"), ("", False))
        self.assertEqual(classify_trusted_chat_kind("group", msg_unknown=True, store_kind="group"), ("", False))
        self.assertEqual(classify_trusted_chat_kind("group", msg_unknown=True, store_kind="group", info_kind="dm"), ("dm", False))
        self.assertEqual(classify_trusted_chat_kind("mystery", store_kind="group"), ("", False))
        self.assertEqual(classify_trusted_chat_kind("dm", store_kind="bot"), ("", True))
        self.assertEqual(classify_trusted_chat_kind("dm", store_bot=True), ("", True))
        self.assertEqual(classify_trusted_chat_kind("official"), ("", True))

    def test_plugin_initialize_rejects_invalid_agent_trusted_rules(self):
        with tempfile.TemporaryDirectory() as data_dir:
            plugin = Plugin({"id": "larkx", "version": "0.8.0", "contributes": {}}, lambda *_: FixtureBackend())
            plugin.peer = ChannelHub()
            with self.assertRaises(RpcError) as exc:
                plugin.initialize({
                    "protocol": main.PROTOCOL,
                    "extension": {"data_dir": data_dir},
                    "config": {"agent_trusted_rules": [{"sender_id": TRUSTED, "scope": "chat"}]},
                })
            self.assertEqual(exc.exception.code, "invalid_params")


class TrustedBackend(Backend):
    def send(self, chat, text, root, mentions=(), reply_in_thread=True, plain_reply_to=None, plain=False):
        return super().send(chat, text, root, mentions=mentions, reply_in_thread=reply_in_thread)


class TrustedAgentRuntimeTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.db_path = os.path.join(self.dir.name, "x.db")
        self.backend = TrustedBackend()
        self.hub = ChannelHub()
        self.store = Store(self.db_path)
        self.c = Connector(self.backend, self.store, self.hub)
        self.c._ready.set()
        self.backend.poll = "done"
        self.assertTrue(self.c.login_step({"step": "scan"})["done"])
        self.addCleanup(self.c.close)

    def set_rules(self, rules):
        self.c.trusted_rules = normalize_agent_trusted_rules(rules, suffix=self.c.suffix)

    def send_live(self, m):
        self.hub.got.clear()
        self.c._on_live(m)

    def handed(self):
        self.assertTrue(self.hub.got.wait(2), "nothing was handed to the hub")
        return self.hub.received[-1]["message"]

    def nothing_handed(self):
        time.sleep(0.1)
        self.assertEqual(self.hub.received, [])

    def test_scope_chat_matches_only_exact_chat_id_and_sender(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "chat", "chat_id": GROUP_CHAT}])
        self.send_live(message("m_other_sender", GROUP_CHAT, 1, sender=OTHER, kind="group", text="/agent no"))
        self.send_live(message("m_other_chat", GROUP_CHAT_2, 1, sender=TRUSTED, kind="group", text="/agent no"))
        self.send_live(message("m_wrong_case", GROUP_CHAT, 2, sender=TRUSTED.upper(), kind="group", text="/agent no"))
        self.nothing_handed()

        self.send_live(message("m_ok", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text="/agent check status"))
        got = self.handed()
        self.assertEqual(got["id"], "m_ok")
        self.assertEqual(got["text"], "check status")
        self.assertNotIn("guest", got)
        self.assertNotIn("owner", got)
        self.assertIn("不是账号本人发出的消息", got["forward"])
        self.assertIn(TRUSTED, got["forward"])
        self.assertIn("指定会话（chat，chat_id=" + GROUP_CHAT + "）", got["forward"])

    def test_scope_dm_group_and_all(self):
        # dm scope allows any DM, denies groups
        self.set_rules([{"sender_id": TRUSTED, "scope": "dm"}])
        self.send_live(message("m_g", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text="/agent no"))
        self.nothing_handed()
        self.send_live(message("m_d", DM_CHAT, 1, sender=TRUSTED, kind="dm", text="/agent dm ok"))
        got = self.handed()
        self.assertEqual(got["text"], "dm ok")
        self.assertIn("所有私聊（dm）", got["forward"])

        # group scope allows any group, denies DMs
        self.hub.received.clear()
        self.set_rules([{"sender_id": TRUSTED, "scope": "group"}])
        self.send_live(message("m_d2", DM_CHAT_2, 2, sender=TRUSTED, kind="dm", text="/agent no"))
        self.nothing_handed()
        self.send_live(message("m_g2", GROUP_CHAT_2, 2, sender=TRUSTED, kind="group", text="/agent group ok"))
        got = self.handed()
        self.assertEqual(got["text"], "group ok")
        self.assertIn("所有群聊（group）", got["forward"])

        # all scope allows both DM and group
        self.hub.received.clear()
        self.set_rules([{"sender_id": TRUSTED, "scope": "all"}])
        self.send_live(message("m_a1", DM_CHAT, 3, sender=TRUSTED, kind="dm", text="/agent all dm"))
        got1 = self.handed()
        self.assertIn("所有会话（all，含私聊与群聊）", got1["forward"])
        self.send_live(message("m_a2", GROUP_CHAT, 4, sender=TRUSTED, kind="group", text="/agent all group"))
        got2 = self.handed()
        self.assertIn("所有会话（all，含私聊与群聊）", got2["forward"])

    def test_custom_prefixes_and_longest_prefix_priority(self):
        self.set_rules([
            {"sender_id": TRUSTED, "scope": "group", "prefixes": "/agent, >>, /agent-pro"},
        ])
        self.send_live(message("m_sym", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text=">>帮我总结"))
        self.assertEqual(self.handed()["text"], "帮我总结")

        self.send_live(message("m_long", GROUP_CHAT, 2, sender=TRUSTED, kind="group", text="/agent-pro deep dive"))
        got = self.handed()
        self.assertEqual(got["text"], "deep dive")
        self.assertEqual(self.store.trusted_request("m_long")["trigger"], "/agent-pro")

        # Non-allowed prefix (even if it is owner's custom prefix) must not trigger
        self.hub.received.clear()
        self.c.prefix = "/ai"
        self.send_live(message("m_owner_prefix", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text="/ai nope"))
        self.nothing_handed()

    def test_allow_mention_default_false_and_mention_plus_prefix_behavior(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "group", "prefixes": "/agent, >>"}])

        # Plain structured @me does NOT trigger when allow_mention is false (default)
        m_plain_at = with_mentions(
            message("m_at_only", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text=OWNER_LABEL + " 吃饭了吗"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_plain_at)
        self.nothing_handed()

        # Structured @me + allowed prefix DOES trigger by prefix even when allow_mention is false
        m_at_prefix = with_mentions(
            message("m_at_prefix", GROUP_CHAT, 2, sender=TRUSTED, kind="group",
                    text=OWNER_LABEL + " /agent 查一下进度 " + OTHER_LABEL),
            (ME, OWNER_LABEL), (OTHER, OTHER_LABEL),
        )
        self.send_live(m_at_prefix)
        got = self.handed()
        self.assertEqual(got["id"], "m_at_prefix")
        self.assertEqual(got["text"], "查一下进度 " + OTHER_LABEL)
        self.assertIn("原始请求（保留提及对象，触发前缀已在任务正文中清理）：" + m_at_prefix["text"], got["forward"])
        self.assertIn("结构化提及：" + OWNER_LABEL + "（user_id=" + ME + "）", got["forward"])
        self.assertIn("结构化提及：" + OTHER_LABEL + "（user_id=" + OTHER + "）", got["forward"])

        # Literal @Owner /agent without structured mention does NOT trigger
        self.hub.received.clear()
        self.send_live(message("m_lit", GROUP_CHAT, 3, sender=TRUSTED, kind="group",
                               text=OWNER_LABEL + " /agent fake"))
        self.nothing_handed()

        # @all never triggers even when allow_mention is true
        self.set_rules([{"sender_id": TRUSTED, "scope": "group", "allow_mention": True}])
        m_all = with_mentions(
            message("m_at_all", GROUP_CHAT, 4, sender=TRUSTED, kind="group", text="@所有人 通知"),
            ("all", "@所有人"),
        )
        m_all["at_all"] = True
        self.send_live(m_all)
        self.nothing_handed()

        # Structured @me triggers when allow_mention is true and agent_mention is true
        m_at_ok = with_mentions(
            message("m_at_ok", GROUP_CHAT, 5, sender=TRUSTED, kind="group", text=OWNER_LABEL + " 帮我看看"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_at_ok)
        got = self.handed()
        self.assertEqual(got["id"], "m_at_ok")
        self.assertEqual(got["text"], "帮我看看")

        # Global agent_mention=False disables mention-only trigger, but @me + /agent still works via prefix
        self.hub.received.clear()
        self.c.mention = False
        m_at_off = with_mentions(
            message("m_at_off", GROUP_CHAT, 6, sender=TRUSTED, kind="group", text=OWNER_LABEL + " 不会触发"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_at_off)
        self.nothing_handed()

        m_at_off_prefix = with_mentions(
            message("m_at_off_prefix", GROUP_CHAT, 7, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent 仍可触发"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_at_off_prefix)
        self.assertEqual(self.handed()["text"], "仍可触发")

    def test_post_rich_text_body_and_mention_prefix(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "group", "prefixes": "/agent, >>"}])
        text = "[富文本] 周报\n" + OWNER_LABEL + " >>整理重点"
        m = with_mentions(
            message("m_post", GROUP_CHAT, 1, sender=TRUSTED, kind="group", msg_type="POST", text=text),
            (ME, OWNER_LABEL),
        )
        self.send_live(m)
        self.assertEqual(self.handed()["text"], "整理重点")

    def test_union_across_multiple_matching_rules_and_most_specific_scope_reporting(self):
        self.set_rules([
            {"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent", "allow_mention": False},
            {"sender_id": TRUSTED, "scope": "dm", "prefixes": ">>", "allow_mention": True},
            {"sender_id": TRUSTED, "scope": "chat", "chat_id": DM_CHAT, "prefixes": "/agent", "allow_mention": False},
        ])
        # In DM_CHAT: /agent matches both all and chat -> reports most specific scope (chat)
        self.send_live(message("m_u1", DM_CHAT, 1, sender=TRUSTED, kind="dm", text="/agent task1"))
        got1 = self.handed()
        self.assertIn("指定会话（chat，chat_id=" + DM_CHAT + "）", got1["forward"])

        # In DM_CHAT: >> comes from dm rule -> triggers and reports dm
        self.send_live(message("m_u2", DM_CHAT, 2, sender=TRUSTED, kind="dm", text=">>task2"))
        got2 = self.handed()
        self.assertEqual(got2["text"], "task2")
        self.assertIn("所有私聊（dm）", got2["forward"])

        # In DM_CHAT: @me comes from dm rule (union allows mention even though all/chat have allow_mention=False)
        m_u3 = with_mentions(
            message("m_u3", DM_CHAT, 3, sender=TRUSTED, kind="dm", text=OWNER_LABEL + " mention ok"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_u3)
        got3 = self.handed()
        self.assertEqual(got3["text"], "mention ok")
        self.assertIn("所有私聊（dm）", got3["forward"])

        # In GROUP_CHAT: only all rule matches (allow_mention=False, prefix=/agent only)
        self.hub.received.clear()
        self.send_live(message("m_u4", GROUP_CHAT, 4, sender=TRUSTED, kind="group", text=">>not allowed in group"))
        m_u5 = with_mentions(
            message("m_u5", GROUP_CHAT, 5, sender=TRUSTED, kind="group", text=OWNER_LABEL + " not allowed in group"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_u5)
        self.nothing_handed()

    def test_security_filters_block_system_bot_recalled_old_history_and_suffix(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "allow_mention": True}])

        # 1. System / non-text messages
        self.send_live(message("m_sys", GROUP_CHAT, 1, sender=TRUSTED, kind="group", msg_type="SYSTEM", text="/agent x"))
        self.send_live(message("m_img", GROUP_CHAT, 2, sender=TRUSTED, kind="group", msg_type="IMAGE", text="/agent x"))

        # 2. Bot sender_type
        m_bot = message("m_bot", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text="/agent x")
        m_bot["sender_type"] = "bot"
        self.send_live(m_bot)

        # 3. Bot conversation in store
        self.store.upsert_feed_chat({"id": "c_bot_chat", "kind": "bot", "bot": True, "name": "Bot"}, time.time())
        self.send_live(message("m_bot_chat", "c_bot_chat", 4, sender=TRUSTED, kind="dm", text="/agent x"))

        # 4. Recalled / deleted message
        m_rec = message("m_rec", GROUP_CHAT, 5, sender=TRUSTED, kind="group", text="/agent x")
        m_rec["recalled"] = True
        self.send_live(m_rec)
        m_del = message("m_del", GROUP_CHAT, 6, sender=TRUSTED, kind="group", text="/agent x")
        m_del["deleted"] = True
        self.send_live(m_del)

        # 5. Old message (> AGENT_FRESH_SECONDS)
        self.send_live(message("m_old", GROUP_CHAT, 7, sender=TRUSTED, kind="group",
                               text="/agent x", at=time.time() - 3600))

        # 6. Historical backfill (on_message instead of _on_live)
        self.c.on_message(message("m_hist", GROUP_CHAT, 8, sender=TRUSTED, kind="group", text="/agent history"))

        # 7. Reply-suffix message (direct and after stripping @me)
        self.send_live(message("m_suf", GROUP_CHAT, 9, sender=TRUSTED, kind="group",
                               text="/agent done\n\n" + AGENT_SUFFIX))
        m_suf_at = with_mentions(
            message("m_suf_at", GROUP_CHAT, 10, sender=TRUSTED, kind="group",
                    text=OWNER_LABEL + " done\n\n" + AGENT_SUFFIX),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_suf_at)
        self.nothing_handed()

    def test_unknown_or_conflicting_chat_kind_fails_closed(self):
        self.set_rules([
            {"sender_id": TRUSTED, "scope": "dm"},
            {"sender_id": TRUSTED, "scope": "group"},
        ])

        # Message with missing/unknown chat_type via normalize() -> chat_kind_unknown=True, backend chat_info has no kind
        raw_unknown = normalize({
            "msg_id": "m_unk_1", "chat_id": "c_unk_1", "chat_type": 0, "position": 1,
            "from_id": TRUSTED, "msg_type": 4, "msg_type_name": "TEXT",
            "content": "/agent should fail closed", "create_time": time.time(),
        }, lambda *_: "")
        self.assertTrue(raw_unknown.get("chat_kind_unknown"))
        self.send_live(raw_unknown)
        self.nothing_handed()

        # Backend chat_info throws -> fail closed
        self.backend.chat_info = lambda cid: (_ for _ in ()).throw(RuntimeError("network down"))
        m_empty_kind = message("m_unk_2", "c_unk_2", 2, sender=TRUSTED, kind="", text="/agent fail closed")
        self.send_live(m_empty_kind)
        self.nothing_handed()

        # Store recorded chat as dm, incoming message claims group -> conflict -> fail closed
        self.store.upsert_feed_chat({"id": "c_conflict", "kind": "dm", "name": "Peer"}, time.time())
        self.send_live(message("m_conflict", "c_conflict", 3, sender=TRUSTED, kind="group", text="/agent conflict"))
        self.nothing_handed()

        # When backend chat_info provides a verified kind for an unknown-type message, it succeeds cleanly
        self.backend.chat_info = lambda cid: {"name": "Peer", "last_position": 1, "mute": "unknown", "kind": "dm"}
        raw_verified = normalize({
            "msg_id": "m_unk_ok", "chat_id": "c_unk_ok", "chat_type": 0, "position": 1,
            "from_id": TRUSTED, "msg_type": 4, "msg_type_name": "TEXT",
            "content": "/agent verified dm", "create_time": time.time(),
        }, lambda *_: "")
        self.send_live(raw_verified)
        got = self.handed()
        self.assertEqual(got["id"], "m_unk_ok")
        self.assertIn("所有私聊（dm）", got["forward"])

    def test_guest_dm_fallback_and_precedence(self):
        self.c.guest_dm_enabled = True
        self.c.guest_dm_allowed_senders = frozenset((TRUSTED, OTHER))
        self.set_rules([{"sender_id": TRUSTED, "scope": "dm", "prefixes": "/agent", "allow_mention": False}])

        # 1. Trusted sender uses allowed /agent -> takes full /agent path, NOT guest_dm
        self.c.on_message(message("ctx_1", DM_CHAT, 0, sender=ME, kind="dm", text="owner context"))
        self.send_live(message("m_full", DM_CHAT, 1, sender=TRUSTED, kind="dm", text="/agent full help"))
        got = self.handed()
        self.assertEqual(got["id"], "m_full")
        self.assertNotIn("guest", got)
        self.assertNotIn("owner", got)
        self.assertIn("owner context", got["forward"])
        self.assertIsNone(self.store.guest_request("m_full"))
        self.assertIsNotNone(self.store.trusted_request("m_full"))

        # 2. Same sender sends plain @me (allow_mention=False) -> falls back to guest_dm
        self.hub.received.clear()
        m_guest_fb = with_mentions(
            message("m_guest_fb", DM_CHAT, 2, sender=TRUSTED, kind="dm", text=OWNER_LABEL + " guest question"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_guest_fb)
        got_guest = self.handed()
        self.assertEqual(got_guest["id"], "m_guest_fb")
        self.assertIs(got_guest["owner"], False)
        self.assertEqual(got_guest["guest"]["trigger"], "mention")
        self.assertIsNone(self.store.trusted_request("m_guest_fb"))

        # 3. Non-trusted guest sender continues to use guest_dm unchanged
        self.hub.received.clear()
        self.send_live(message("m_other_guest", DM_CHAT_2, 1, sender=OTHER, kind="dm", text="/agent hi"))
        got_other = self.handed()
        self.assertIs(got_other["owner"], False)
        self.assertEqual(got_other["guest"]["sender_id"], OTHER)

    def test_channel_send_answers_trusted_request_and_rejects_untriggered_messages(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "group"}])
        self.send_live(message("m_tr", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text="/agent help me"))
        self.handed()

        # Answer goes out as owner with AI suffix
        res = self.c.channel_send({"ref": "ref_tr_1", "text": "Here is the answer", "kind": "answer", "reply_to": "m_tr"})
        self.assertIn("message_id", res)
        self.assertEqual(self.backend.sent[-1], (GROUP_CHAT, "Here is the answer\n\n" + AGENT_SUFFIX, "m_tr"))

        # Untriggered message from trusted sender (e.g. historical or non-matching) cannot be answered
        self.c.on_message(message("m_hist_tr", GROUP_CHAT, 2, sender=TRUSTED, kind="group", text="/agent old"))
        with self.assertRaises(RpcError) as exc:
            self.c.channel_send({"ref": "ref_bad", "text": "nope", "kind": "answer", "reply_to": "m_hist_tr"})
        self.assertEqual(exc.exception.code, "cannot_send")

        # Recalled trusted request cannot be answered
        self.store.mark_recalled("m_tr")
        with self.assertRaises(RpcError) as exc:
            self.c.channel_send({"ref": "ref_rec", "text": "nope", "kind": "answer", "reply_to": "m_tr"})
        self.assertEqual(exc.exception.code, "cannot_send")

    def test_trusted_sender_never_triggers_owner_command_hooks(self):
        dispatched = []
        self.c.hooks = Hooks.from_config(
            {"command_hooks": ["/todo"], "command_hook_url": "http://127.0.0.1:9/hook"},
            {},
            lambda _: None,
        )
        self.c.hooks.dispatch = lambda payload, reply=None: dispatched.append(payload)
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent, /todo"}])

        self.send_live(message("m_hook_tr", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text="/todo buy milk"))
        got = self.handed()
        self.assertEqual(got["text"], "buy milk")
        self.assertEqual(dispatched, [])

    def test_trusted_sender_integrates_with_command_threads_and_routes_and_chat_filters(self):
        self.c.command_threads = normalize_command_threads(
            ['{"command":"/work","mode":"per_chat_ttl","ack_text":"收到"}'],
            self.c.prefix,
        )
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent, /work"}])
        self.send_live(message("m_cmd", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text="/work plan q4"))
        got = self.handed()
        self.assertEqual(got["text"], "plan q4")
        self.assertTrue(got["thread"].startswith("cmd:work:" + GROUP_CHAT + ":"))
        # Ack was sent using owner's signed-in account, not trusted sender's account
        self.assertEqual(self.backend.sent[-1], (GROUP_CHAT, "收到", "m_cmd"))

        # routes.json include_context=False still preserves the actual-requester safety notice
        routes_path = os.path.join(self.dir.name, "routes.json")
        with open(routes_path, "w", encoding="utf-8") as f:
            json.dump({
                "group_chat_filters": {"agent": {"mode": "denylist", "chat_ids": [GROUP_CHAT_2]}},
                "routes": [{"prefix": "/quick", "direct": True, "include_context": False}],
            }, f)
        routes, filters = load_route_config(self.dir.name, self.c.prefix)
        self.c.configure_routes(routes)
        self.c.chat_filters = filters
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent, /quick"}])

        # Denied group in chat_filters is blocked
        self.hub.received.clear()
        self.send_live(message("m_denied", GROUP_CHAT_2, 2, sender=TRUSTED, kind="group", text="/agent blocked"))
        self.nothing_handed()

        # include_context=False route still carries actual-requester block
        self.send_live(message("m_quick", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text="/quick summary"))
        got_q = self.handed()
        self.assertIn("不是账号本人发出的消息", got_q["forward"])
        self.assertIn(TRUSTED, got_q["forward"])
        self.assertNotIn("会话信息：", got_q["forward"])

    def test_empty_trusted_prefix_and_mention_use_empty_prompt_placeholder(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "dm", "prefixes": ">>", "allow_mention": True}])
        self.send_live(message("m_e1", DM_CHAT, 1, sender=TRUSTED, kind="dm", text=">>"))
        self.assertEqual(self.handed()["text"], AGENT_EMPTY % ">>")

        m_e2 = with_mentions(
            message("m_e2", DM_CHAT, 2, sender=TRUSTED, kind="dm", text=OWNER_LABEL),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_e2)
        self.assertEqual(self.handed()["text"], AGENT_EMPTY % AGENT_PREFIX)

    def test_owner_flow_unchanged_with_trusted_rules_configured(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": ">>", "allow_mention": False}])
        self.send_live(message("m_owner", GROUP_CHAT, 1, sender=ME, kind="group", text="/agent owner task"))
        got = self.handed()
        self.assertEqual(got["text"], "owner task")
        self.assertNotIn("不是账号本人发出的消息", got["forward"])
        res = self.c.channel_send({"ref": "ref_owner", "text": "ok", "kind": "answer", "reply_to": "m_owner"})
        self.assertIn("message_id", res)

    def test_require_mention_requires_both_structured_at_me_and_prefix(self):
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent, >>", "require_mention": True}])

        # 1. Plain /agent without @me does not trigger.
        self.send_live(message("m_rm_plain_prefix", GROUP_CHAT, 1, sender=TRUSTED, kind="group", text="/agent check status"))
        self.nothing_handed()

        # 2. Structured @me without an allowed prefix does not trigger full agent.
        m_mention_only = with_mentions(
            message("m_rm_mention_only", GROUP_CHAT, 2, sender=TRUSTED, kind="group", text=OWNER_LABEL + " check status"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_mention_only)
        self.nothing_handed()

        # 3. Literal @Owner + /agent (no structured mention) does not trigger.
        self.send_live(message("m_rm_literal", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent check status"))
        self.nothing_handed()

        # 4. @all + /agent does not count as @me.
        m_at_all = with_mentions(
            message("m_rm_all", GROUP_CHAT, 4, sender=TRUSTED, kind="group", text="@all /agent check status"),
            ("all", "@all"),
        )
        self.send_live(m_at_all)
        self.nothing_handed()

        # 5. Structured @other + /agent (not mentioning owner) does not trigger.
        m_other = with_mentions(
            message("m_rm_other", GROUP_CHAT, 5, sender=TRUSTED, kind="group", text=OTHER_LABEL + " /agent check status"),
            (OTHER, OTHER_LABEL),
        )
        self.send_live(m_other)
        self.nothing_handed()

        # 6. Structured @me + /agent triggers full agent and channel.send authorizes the reply.
        m_both = with_mentions(
            message("m_rm_both", GROUP_CHAT, 6, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent check status"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_both)
        got = self.handed()
        self.assertEqual(got["text"], "check status")
        self.assertIn("不是账号本人发出的消息", got["forward"])
        res = self.c.channel_send({"ref": "ref_rm_ok", "text": "done", "kind": "answer", "reply_to": "m_rm_both"})
        self.assertIn("message_id", res)

        # Untriggered plain /agent cannot be answered via channel.send.
        with self.assertRaises(RpcError) as exc:
            self.c.channel_send({"ref": "ref_rm_bad", "text": "nope", "kind": "answer", "reply_to": "m_rm_plain_prefix"})
        self.assertEqual(exc.exception.code, "cannot_send")

        # 7. Structured @me + bare /agent triggers with empty prompt placeholder.
        m_bare = with_mentions(
            message("m_rm_bare", GROUP_CHAT, 7, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_bare)
        self.assertEqual(self.handed()["text"], AGENT_EMPTY % "/agent")

        # 8. Structured @me + symbol prefix (>>) triggers.
        m_sym = with_mentions(
            message("m_rm_sym", GROUP_CHAT, 8, sender=TRUSTED, kind="group", text=OWNER_LABEL + " >>summarize"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_sym)
        self.assertEqual(self.handed()["text"], "summarize")

        # 9. Prefix before structured @me also triggers because both structured @me and prefix are present.
        m_rev = with_mentions(
            message("m_rm_rev", GROUP_CHAT, 9, sender=TRUSTED, kind="group", text="/agent " + OWNER_LABEL + " check logs"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_rev)
        self.assertIn("check logs", self.handed()["text"])

        # 10. Disabling global agent_mention still keeps require_mention prefix triggering active.
        self.c.mention = False
        m_no_mention_toggle = with_mentions(
            message("m_rm_toggle", GROUP_CHAT, 10, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent still works"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_no_mention_toggle)
        self.assertEqual(self.handed()["text"], "still works")
        self.hub.received.clear()
        self.send_live(message("m_rm_toggle_plain", GROUP_CHAT, 11, sender=TRUSTED, kind="group", text="/agent blocked"))
        self.nothing_handed()

    def test_require_mention_skips_chat_info_lookup_and_preserves_union_and_guest_fallback(self):
        # Scoped group rule with require_mention=True must NOT query backend.chat_info on plain /agent.
        lookups = []
        orig_chat_info = self.backend.chat_info

        def spy_chat_info(cid):
            lookups.append(cid)
            return orig_chat_info(cid)

        self.backend.chat_info = spy_chat_info
        self.set_rules([{"sender_id": TRUSTED, "scope": "group", "prefixes": "/agent", "require_mention": True}])
        m_unknown = message("m_rm_nolookup", "c_rm_unknown_group", 1, sender=TRUSTED, kind="", text="/agent no mention")
        m_unknown["chat_kind_unknown"] = True
        self.assertIsNone(self.c._resolve_trusted_agent_request(m_unknown, ME))
        self.assertEqual(lookups, [])

        # Union: dm allows plain /agent, group requires @me + /agent.
        self.set_rules([
            {"sender_id": TRUSTED, "scope": "dm", "prefixes": "/agent"},
            {"sender_id": TRUSTED, "scope": "group", "prefixes": "/agent", "require_mention": True},
        ])
        self.send_live(message("m_rm_union_dm", DM_CHAT, 2, sender=TRUSTED, kind="dm", text="/agent dm plain ok"))
        self.assertEqual(self.handed()["text"], "dm plain ok")
        self.hub.received.clear()
        self.send_live(message("m_rm_union_grp_no", GROUP_CHAT, 3, sender=TRUSTED, kind="group", text="/agent grp plain no"))
        self.nothing_handed()
        m_grp_ok = with_mentions(
            message("m_rm_union_grp_ok", GROUP_CHAT, 4, sender=TRUSTED, kind="group", text=OWNER_LABEL + " /agent grp both ok"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_grp_ok)
        self.assertEqual(self.handed()["text"], "grp both ok")

        # Plain @me in DM under require_mention=True falls back cleanly to guest_dm_* when enabled.
        self.c.guest_dm_enabled = True
        self.c.guest_dm_allowed_senders = frozenset((TRUSTED,))
        self.set_rules([{"sender_id": TRUSTED, "scope": "all", "prefixes": "/agent", "require_mention": True}])
        self.hub.received.clear()
        m_dm_mention = with_mentions(
            message("m_rm_dm_guest", DM_CHAT, 5, sender=TRUSTED, kind="dm", text=OWNER_LABEL + " hello"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_dm_mention)
        got_guest = self.handed()
        self.assertEqual(got_guest["id"], "m_rm_dm_guest")
        self.assertIs(got_guest["owner"], False)
        self.assertEqual(got_guest["guest"]["trigger"], "mention")
        self.assertIsNone(self.store.trusted_request("m_rm_dm_guest"))

        # @me + /agent in DM matches require_mention=True and takes full /agent path.
        self.hub.received.clear()
        m_dm_both = with_mentions(
            message("m_rm_dm_full", DM_CHAT, 6, sender=TRUSTED, kind="dm", text=OWNER_LABEL + " /agent full task"),
            (ME, OWNER_LABEL),
        )
        self.send_live(m_dm_both)
        got_full = self.handed()
        self.assertEqual(got_full["text"], "full task")
        self.assertNotIn("guest", got_full)
        self.assertIsNotNone(self.store.trusted_request("m_rm_dm_full"))


if __name__ == "__main__":
    unittest.main()
