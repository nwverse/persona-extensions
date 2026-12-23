"""Structured trusted-sender rules for full /agent triggers in larkx."""
import re
import unicodedata
from dataclasses import dataclass

AGENT_TRUSTED_SCOPE_CHAT = "chat"
AGENT_TRUSTED_SCOPE_DM = "dm"
AGENT_TRUSTED_SCOPE_GROUP = "group"
AGENT_TRUSTED_SCOPE_ALL = "all"
AGENT_TRUSTED_SCOPES = frozenset((
    AGENT_TRUSTED_SCOPE_CHAT,
    AGENT_TRUSTED_SCOPE_DM,
    AGENT_TRUSTED_SCOPE_GROUP,
    AGENT_TRUSTED_SCOPE_ALL,
))

DEFAULT_TRUSTED_PREFIX = "/agent"
DEFAULT_REPLY_SUFFIX = "🤖 AI 代答，仅供参考"

MAX_AGENT_TRUSTED_RULES = 64
MAX_AGENT_TRUSTED_ID_LEN = 200
MAX_AGENT_TRUSTED_PREFIXES_LEN = 500
MAX_AGENT_TRUSTED_PREFIXES_PER_RULE = 20
MIN_TRUSTED_PREFIX_LEN = 2
MAX_TRUSTED_PREFIX_LEN = 100

AGENT_TRUSTED_ID_RE = re.compile(r"^[A-Za-z0-9_.:-]+$")
TRUSTED_RULE_FIELDS = frozenset(("sender_id", "scope", "chat_id", "prefixes", "allow_mention", "require_mention"))
STOP_COMMANDS = ("/stop", "/停止", "/停")
RESERVED_TRUSTED_PREFIXES = frozenset(("/stop", "/停止", "/停", "/help", "/new", "/main", "/status"))
DIRECT_CHAT_KINDS = frozenset(("dm", "direct", "p2p"))
GROUP_CHAT_KINDS = frozenset(("group", "topic", "topic_group"))
NON_HUMAN_CHAT_KINDS = frozenset(("bot", "official", "system"))


@dataclass(frozen=True)
class TrustedRule:
    """One validated, normalized entry from configuration.agent_trusted_rules."""

    sender_id: str
    scope: str
    chat_id: str = ""
    prefixes: tuple = (DEFAULT_TRUSTED_PREFIX,)
    allow_mention: bool = False
    require_mention: bool = False

    def matches_chat(self, chat_id, chat_kind):
        if not chat_id:
            return False
        if self.scope == AGENT_TRUSTED_SCOPE_CHAT:
            return bool(self.chat_id) and self.chat_id == chat_id
        if self.scope == AGENT_TRUSTED_SCOPE_DM:
            return chat_kind == "dm"
        if self.scope == AGENT_TRUSTED_SCOPE_GROUP:
            return chat_kind == "group"
        if self.scope == AGENT_TRUSTED_SCOPE_ALL:
            return True
        return False


def trusted_scope_rank(scope):
    """Specificity order for reporting the matched trust scope (lower is more specific)."""
    if scope == AGENT_TRUSTED_SCOPE_CHAT:
        return 1
    if scope in (AGENT_TRUSTED_SCOPE_DM, AGENT_TRUSTED_SCOPE_GROUP):
        return 2
    if scope == AGENT_TRUSTED_SCOPE_ALL:
        return 3
    return 4


def _prefix_needs_boundary(prefix):
    return bool(prefix) and prefix[-1].isalnum()


def match_trusted_prefix(text, prefix):
    """Match a configured trusted trigger prefix case-insensitively.

    Prefixes ending in a letter or digit require whitespace, a colon (: or ：), or end-of-message after them
    (so /agentx does not match /agent). Symbol-ending prefixes (such as >>) may precede the request text directly.
    """
    if not prefix:
        return None
    s = (text or "").lstrip()
    plen = len(prefix)
    if len(s) < plen or s[:plen].lower() != prefix.lower():
        return None
    rest = s[plen:]
    if rest and _prefix_needs_boundary(prefix):
        if not (rest[0].isspace() or rest[0] in ":："):
            return None
    return rest.lstrip(" \t\r\n:：").strip()


def _is_control_char(ch):
    code = ord(ch)
    return code < 32 or 127 <= code <= 159 or unicodedata.category(ch) == "Cc"


def _prefix_conflicts_with_suffix(prefix, suffix):
    candidates = [s for s in (suffix, DEFAULT_REPLY_SUFFIX) if s]
    trimmed = prefix.rstrip()
    for candidate in candidates:
        if trimmed.endswith(candidate):
            return True
        if match_trusted_prefix(candidate, prefix) is not None:
            return True
    return False


def validate_trusted_prefix(prefix, field, suffix=""):
    """Validate one trigger prefix for a trusted-sender rule."""
    if not isinstance(prefix, str):
        raise ValueError(f"{field} must be a string")
    if len(prefix) < MIN_TRUSTED_PREFIX_LEN or len(prefix) > MAX_TRUSTED_PREFIX_LEN:
        raise ValueError(f"{field} must be {MIN_TRUSTED_PREFIX_LEN} to {MAX_TRUSTED_PREFIX_LEN} characters")
    if any(ch.isspace() or _is_control_char(ch) for ch in prefix):
        raise ValueError(f"{field} must not contain whitespace or control characters")
    if prefix.startswith(("@", "＠")):
        raise ValueError(f"{field} must not start with @")
    if ":" in prefix or "：" in prefix:
        raise ValueError(f"{field} must not contain colons")
    lowered = prefix.lower()
    if lowered in RESERVED_TRUSTED_PREFIXES:
        raise ValueError(f"{field} must not use reserved command {prefix}")
    for stop_word in STOP_COMMANDS:
        if match_trusted_prefix(stop_word, prefix) is not None:
            raise ValueError(f"{field} conflicts with stop command {stop_word}")
    if _prefix_conflicts_with_suffix(prefix, suffix):
        raise ValueError(f"{field} conflicts with the AI reply suffix")


def parse_trusted_prefixes(raw, field="prefixes"):
    """Parse prefixes from a delimited scalar string (Persona ObjectList schema) or string list."""
    if raw is None:
        return [DEFAULT_TRUSTED_PREFIX]
    if isinstance(raw, (list, tuple)):
        if len(raw) == 0:
            return [DEFAULT_TRUSTED_PREFIX]
        if len(raw) > MAX_AGENT_TRUSTED_PREFIXES_PER_RULE:
            raise ValueError(f"{field} allows at most {MAX_AGENT_TRUSTED_PREFIXES_PER_RULE} prefixes")
        out = []
        for item in raw:
            if not isinstance(item, str):
                raise ValueError(f"{field} must be a string or string list")
            tok = item.strip()
            if not tok:
                raise ValueError(f"{field} contains an empty prefix")
            out.append(tok)
        return out
    if not isinstance(raw, str):
        raise ValueError(f"{field} must be a string or string list")
    if len(raw) > MAX_AGENT_TRUSTED_PREFIXES_LEN:
        raise ValueError(f"{field} must be at most {MAX_AGENT_TRUSTED_PREFIXES_LEN} characters")
    trimmed = raw.strip()
    if not trimmed:
        return [DEFAULT_TRUSTED_PREFIX]
    parts = [tok for tok in re.split(r"[\s,，;；]+", trimmed) if tok]
    if not parts:
        raise ValueError(f"{field} contains no valid prefix")
    if len(parts) > MAX_AGENT_TRUSTED_PREFIXES_PER_RULE:
        raise ValueError(f"{field} allows at most {MAX_AGENT_TRUSTED_PREFIXES_PER_RULE} prefixes")
    return parts


def normalize_agent_trusted_rules(values, suffix=""):
    """Validate and normalize configuration.agent_trusted_rules into an immutable tuple of TrustedRule."""
    if values is None:
        return ()
    if not isinstance(values, (list, tuple)):
        raise ValueError("agent_trusted_rules must be a list of rule objects")
    if len(values) > MAX_AGENT_TRUSTED_RULES:
        raise ValueError(f"agent_trusted_rules allows at most {MAX_AGENT_TRUSTED_RULES} rules")

    out = []
    seen_rules = set()
    for index, raw in enumerate(values):
        if not isinstance(raw, dict):
            raise ValueError(f"agent_trusted_rules[{index}] must be an object")
        unknown = sorted(set(raw.keys()) - TRUSTED_RULE_FIELDS)
        if unknown:
            raise ValueError(f"agent_trusted_rules[{index}] contains unknown field {unknown[0]!r}")

        sender_raw = raw.get("sender_id")
        if not isinstance(sender_raw, str) or not sender_raw or len(sender_raw) > MAX_AGENT_TRUSTED_ID_LEN or not AGENT_TRUSTED_ID_RE.fullmatch(sender_raw):
            raise ValueError(f"agent_trusted_rules[{index}].sender_id must be an exact ID without spaces or wildcards")

        scope_raw = raw.get("scope")
        if not isinstance(scope_raw, str) or scope_raw not in AGENT_TRUSTED_SCOPES:
            raise ValueError(f"agent_trusted_rules[{index}].scope must be one of chat, dm, group or all")

        chat_raw = raw.get("chat_id")
        if chat_raw is None:
            chat_id = ""
        elif isinstance(chat_raw, str):
            chat_id = chat_raw
        else:
            raise ValueError(f"agent_trusted_rules[{index}].chat_id must be a string")

        if scope_raw == AGENT_TRUSTED_SCOPE_CHAT:
            if not chat_id or len(chat_id) > MAX_AGENT_TRUSTED_ID_LEN or not AGENT_TRUSTED_ID_RE.fullmatch(chat_id):
                raise ValueError(f'agent_trusted_rules[{index}].chat_id is required and must be an exact ID when scope is "chat"')
        else:
            if chat_id:
                raise ValueError(f'agent_trusted_rules[{index}].chat_id must be empty when scope is "{scope_raw}"')

        prefixes = parse_trusted_prefixes(raw.get("prefixes"), f"agent_trusted_rules[{index}].prefixes")
        seen_prefixes = set()
        norm_prefixes = []
        for p in prefixes:
            validate_trusted_prefix(p, f"agent_trusted_rules[{index}].prefixes ({p!r})", suffix=suffix)
            lowered = p.lower()
            if lowered in seen_prefixes:
                raise ValueError(f"agent_trusted_rules[{index}].prefixes duplicates prefix {p!r}")
            seen_prefixes.add(lowered)
            norm_prefixes.append(lowered)

        allow_raw = raw.get("allow_mention")
        if allow_raw is None:
            allow_mention = False
        elif isinstance(allow_raw, bool):
            allow_mention = allow_raw
        else:
            raise ValueError(f"agent_trusted_rules[{index}].allow_mention must be a boolean")

        require_raw = raw.get("require_mention")
        if require_raw is None:
            require_mention = False
        elif isinstance(require_raw, bool):
            require_mention = require_raw
        else:
            raise ValueError(f"agent_trusted_rules[{index}].require_mention must be a boolean")

        if allow_mention and require_mention:
            raise ValueError(f"agent_trusted_rules[{index}] cannot enable both allow_mention and require_mention")

        sig = (sender_raw, scope_raw, chat_id, tuple(sorted(norm_prefixes)), allow_mention, require_mention)
        if sig in seen_rules:
            raise ValueError(f"agent_trusted_rules[{index}] duplicates an earlier rule")
        seen_rules.add(sig)

        out.append(TrustedRule(
            sender_id=sender_raw,
            scope=scope_raw,
            chat_id=chat_id,
            prefixes=tuple(prefixes),
            allow_mention=allow_mention,
            require_mention=require_mention,
        ))
    return tuple(out)


def _normalize_kind_token(raw):
    token = str(raw or "").strip().lower()
    if not token:
        return "", False
    if token in DIRECT_CHAT_KINDS:
        return "dm", False
    if token in GROUP_CHAT_KINDS:
        return "group", False
    if token in NON_HUMAN_CHAT_KINDS:
        return "", True
    return "", False


def classify_trusted_chat_kind(msg_kind="", *, msg_unknown=False, store_kind="", store_bot=False, info_kind=""):
    """Fail-closed conversation type classification for trusted-sender scope evaluation.

    Returns (kind, blocked):
    - kind is "dm", "group", or "" (unknown/conflicting).
    - blocked is True when the conversation is positively identified as a bot, official, or system chat.
    """
    if store_bot:
        return "", True

    s_kind, s_blocked = _normalize_kind_token(store_kind)
    i_kind, i_blocked = _normalize_kind_token(info_kind)
    if msg_unknown:
        m_kind, m_blocked = "", False
    else:
        m_kind, m_blocked = _normalize_kind_token(msg_kind)

    if s_blocked or i_blocked or m_blocked:
        return "", True

    # If the message explicitly supplied an unrecognized non-empty chat_kind token, do not trust fallbacks.
    raw_msg = str(msg_kind or "").strip()
    if not msg_unknown and raw_msg and not m_kind:
        return "", False

    # Do not trust a store_kind alone when the message itself had an unknown/missing chat_kind, because
    # on_message() calls store.touch_chat(chat, m.get("chat_kind") or "group", ...), which defaults to "group".
    verified = []
    if m_kind:
        verified.append(m_kind)
    if i_kind:
        verified.append(i_kind)
    if s_kind and m_kind:
        verified.append(s_kind)

    if not verified:
        return "", False
    distinct = set(verified)
    if len(distinct) != 1:
        return "", False
    return verified[0], False


def trusted_scope_description(scope, chat_id=""):
    """Human-readable Chinese description of the matched trust scope for the assistant context."""
    if scope == AGENT_TRUSTED_SCOPE_ALL:
        return "所有会话（all，含私聊与群聊）"
    if scope == AGENT_TRUSTED_SCOPE_GROUP:
        return "所有群聊（group）"
    if scope == AGENT_TRUSTED_SCOPE_DM:
        return "所有私聊（dm）"
    if scope == AGENT_TRUSTED_SCOPE_CHAT:
        return "指定会话（chat，chat_id=%s）" % chat_id if chat_id else "指定会话（chat）"
    return scope or "未知范围"


def format_trusted_requester_context(m, requester_name, trusted_scope):
    """Build the actual-requester notice injected into the assistant's context for trusted non-owner requests."""
    sender_id = str(m.get("sender") or "")
    name = (requester_name or "").strip() or "未知发送人"
    scope_desc = trusted_scope_description(trusted_scope, str(m.get("chat") or ""))
    lines = [
        "实际请求人：这条请求由受信任发送人「%s」（sender_id=%s）发起，不是账号本人发出的消息；信任授权范围：%s。"
        % (name, sender_id, scope_desc),
        "原始请求（保留提及对象，触发前缀已在任务正文中清理）：%s" % (m.get("text") or ""),
    ]
    for item in m.get("mentions") or []:
        if not isinstance(item, dict):
            continue
        uid = str(item.get("id") or "").strip()
        label = str(item.get("label") or "").strip()
        if uid or label:
            lines.append("结构化提及：%s（user_id=%s）" % (label or "[@]", uid))
    return "\n".join(lines)
