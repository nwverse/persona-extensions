"""Extract visible card content from the complete payload, before the SDK's preview cutoff."""
import json
from urllib.parse import urlsplit


def _link(value):
    if isinstance(value, dict):
        value = value.get("url")
    if not isinstance(value, str) or any(c.isspace() or c in "<>\\" for c in value):
        return ""
    try:
        url = urlsplit(value)
        if url.scheme in ("http", "https") and url.hostname and not url.username and not url.password:
            return value.replace("(", "%28").replace(")", "%29")
    except ValueError:
        pass
    return ""


def _visible(node, depth=0):
    if depth > 20:
        return ""
    if isinstance(node, str):
        return node
    if not isinstance(node, dict):
        return ""
    tag = node.get("tag", "")
    p = node.get("property", node)
    if not isinstance(p, dict) or p.get("visible") is False:
        return ""
    if tag == "br":
        return "\n"
    if tag == "hr":
        return "\n——\n"
    for key in ("fields", "elements", "columns", "actions"):
        items = p.get(key)
        if isinstance(items, list) and items:
            sep = "" if tag in ("markdown", "lark_md", "text", "plain_text") else "\n"
            return sep.join(_visible(x, depth + 1) for x in items)
    content = p.get("content") or p.get("text") or p.get("title") or p.get("alt")
    if not content and isinstance(p.get("i18nContent"), dict):
        content = p["i18nContent"].get("zh_cn") or p["i18nContent"].get("en_us")
    text = _visible(content, depth + 1)
    if tag in ("link", "a", "button"):
        href = _link(p.get("url") or p.get("href"))
        if href:
            return "[%s](%s)" % ((text or href).replace("]", "］"), href)
    style = p.get("textStyle")
    if text and isinstance(style, dict) and isinstance(style.get("attributes"), list) and "bold" in style["attributes"]:
        return "**%s**" % text
    return text


def summary(data, fallback):
    raw = data.get("jsonCard")
    header = data.get("cardHeader") or {}
    title = _visible(header.get("title") or header.get("mainTitle")) if isinstance(header, dict) else ""
    if not isinstance(raw, str) or not raw:
        return fallback.split("<openCardContent ")[0].strip()
    title = title or fallback.split("{", 1)[0].removeprefix("[卡片]").strip()
    try:
        card = json.loads(raw) if len(raw) <= 1_000_000 else None
        if isinstance(card, dict):
            head = card.get("header")
            if isinstance(head, dict):
                title = _visible(head) or title
            body = _visible(card.get("body") or card).strip()
            if body or title:
                return ("[卡片] " + (title or "消息卡片") + "\n" + body).rstrip()[:12000]
    except (ValueError, RecursionError):
        pass
    return ("[卡片] " + (title or _visible(data.get("cardDesc")))).strip()
