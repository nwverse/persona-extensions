"""The extension's page (contributes.ui "packs", placement extension_page): the engine's state, the character library
with its active pack, and how to upload a pack and connect the realtime voice extension.

Views use only UI-version-1 components (text, metric, progress, row, button, link, divider), so every app draws them.
Runtime UI text is Chinese, like the manifest. Actions:
  retry            install the dependencies again now
  open:<h>         a pack's details (h: the first 12 hex digits of the pack id's SHA-256, so ids of any length fit the
                   128-character action id; resolved against the live list)
  activate:<h>     make that pack the active one (from the next call)
  delete:<h>       delete that pack, every kept version (the app asks for confirmation first)
  back             the list
State is "" for the list and {"view": "pack", "pack": "<id>"} (JSON) for a pack's details.
"""
import hashlib
import json

from .client import EngineError

ID = "packs"
DOCS = "https://github.com/nwverse/persona-extensions/blob/main/docs/extensions/avatar2d.md"
WARNINGS_SHOWN = 5
MiB = 1024 * 1024

STATE_TEXT = {
    "installing": ("正在安装依赖", "caution"),
    "starting": ("正在启动", "caution"),
    "ready": ("运行中", "positive"),
    "error": ("出错了", "danger"),
    "stopped": ("已停止", "neutral"),
}
# Phases of a dependency failure that 重试 can fix (a missing Python or pip needs the owner first, then a restart).
RETRYABLE = ("failed", "disk", "python", "pip")
PINNED = ("设置里填了「本机角色包目录」，通话一直用那个目录里的角色包。要换成角色库里的角色，"
          "先在扩展设置里把它清空。")


def short(pack_id):
    return hashlib.sha256(pack_id.encode("utf-8")).hexdigest()[:12]


def size_text(n):
    if not isinstance(n, (int, float)) or isinstance(n, bool) or n < 0:
        return ""
    if n >= 1024 * MiB:
        return "%.1f GB" % (n / (1024 * MiB))
    if n >= MiB:
        return "%.1f MB" % (n / MiB)
    return "%d KB" % max(1, round(n / 1024))


def _count(value):
    """A warnings count from either a number or a list of problems."""
    if isinstance(value, bool):
        return 0
    if isinstance(value, int):
        return value
    if isinstance(value, list):
        return len(value)
    return 0


def warnings_of(pack):
    if "warnings" in pack:
        return _count(pack.get("warnings"))
    report = pack.get("report")
    return _count(report.get("warnings")) if isinstance(report, dict) else 0


def _text(text, style=None):
    item = {"type": "text", "text": text[:2000]}
    if style:
        item["style"] = style
    return item


def _canvas(pack):
    size = pack.get("size")
    if isinstance(size, list) and len(size) == 2 and all(isinstance(v, int) for v in size):
        return "%d×%d" % (size[0], size[1])
    return ""


def pack_row(pack, pinned=False):
    """One library row. pinned: the pack_path setting is in force, so only the local directory's pack is in use and a
    library pack the library has selected gets no 当前 badge."""
    pid = str(pack.get("id") or "")
    parts = [pid]
    if pack.get("version") is not None:
        parts.append("第 %s 版" % pack["version"])
    parts += [p for p in (_canvas(pack), size_text(pack.get("bytes"))) if p]
    if pack.get("source") == "local":
        parts.append("本机目录")
    n = warnings_of(pack)
    if n:
        parts.append("%d 条提醒" % n)
    row = {"type": "row", "key": "pack-" + short(pid), "title": str(pack.get("label") or pid)[:200],
           "subtitle": " · ".join(parts)[:2000], "action": {"id": "open:" + short(pid)}}
    if pack.get("source") == "local" if pinned else pack.get("active"):
        row["badge"] = {"text": "当前", "tone": "positive"}
    return row


def _quality_text(status, settings):
    q = status.get("quality") if isinstance(status, dict) else None
    side = fps = None
    portrait = None
    if isinstance(q, dict):
        side = q.get("pick") or q.get("side")  # the engine's self-test result ("pick": 512 or 720)
        fps = q.get("fps")
        sizes = q.get("sizes")
        if isinstance(sizes, dict) and sizes:
            portrait = str(next(iter(sizes)))   # the usual call size the engine prepared, e.g. "448x768"
    if not isinstance(side, (int, str)) or isinstance(side, bool):
        side = None if settings.quality == "auto" else settings.quality
    if not side:
        return "自动"
    text = "方形 %s" % side
    if portrait and "x" in portrait:
        text = "竖屏 %s，%s" % (portrait.replace("x", "×"), text)
    text += " · 每秒 %s 帧" % (fps or 25)
    if settings.quality == "auto":
        text += "（方形大小自动）"
    return text


def engine_section(ext):
    st = ext.status()
    state = st.get("state") or "installing"
    label, tone = STATE_TEXT.get(state, (state, "neutral"))
    items = [{"type": "metric", "key": "state", "label": "引擎", "value": label, "tone": tone}]
    if st.get("message") and state != "ready":
        items.append(_text(st["message"], "secondary"))
    if state == "installing" and isinstance(st.get("total"), int) and st["total"] > 0:
        done = min(int(st.get("done") or 0), st["total"])
        items.append({"type": "progress", "key": "progress", "label": "安装依赖", "ratio": done / st["total"],
                      "detail": "%d/%d" % (done, st["total"])})
    if state == "error" and st.get("phase") in RETRYABLE:
        items.append({"type": "button", "key": "retry", "title": "重试", "action": {"id": "retry"}})
    engine_status = None
    if state == "ready":
        try:
            engine_status = ext.engine.status()
        except EngineError as e:
            items.append(_text("读不到引擎状态：" + e.message, "secondary"))
    if isinstance(engine_status, dict):
        active = engine_status.get("active") if isinstance(engine_status.get("active"), dict) else {}
        if active.get("pack") or engine_status.get("pack"):
            name = active.get("label") or active.get("pack") or engine_status.get("pack")
            version = active.get("version", engine_status.get("version"))
            value = "%s（第 %s 版）" % (name, version) if version is not None else str(name)
            items.append({"type": "metric", "key": "active", "label": "当前角色", "value": value[:200]})
        sessions, most = engine_status.get("sessions"), engine_status.get("max_sessions")
        if isinstance(sessions, int) and isinstance(most, int):
            items.append({"type": "metric", "key": "calls", "label": "通话", "value": "%d / %d" % (sessions, most)})
        items.append({"type": "metric", "key": "quality", "label": "画面", "value": _quality_text(engine_status,
                                                                                               ext.settings)})
        library = engine_status.get("library")
        if isinstance(library, dict) and isinstance(library.get("bytes"), int):
            limit = library.get("limit") or 1024 * MiB
            items.append({"type": "metric", "key": "usage", "label": "角色库占用",
                          "value": "%s / %s" % (size_text(library["bytes"]), size_text(limit))})
    return {"title": "引擎", "items": items}, state


def pinned(ext, flag=None):
    """Whether the pack_path setting is in force: then every call uses that directory and the engine refuses to switch
    the active pack, so the page offers no 设为当前. flag is GET /packs' "pack_path" when the caller has it; the
    extension's own setting says the same (the supervisor passes --pack-path exactly when it is set)."""
    return flag if isinstance(flag, bool) else bool(ext.settings.pack_path)


def library_section(ext):
    try:
        lib = ext.engine.library(versions=False)
    except EngineError as e:
        return {"title": "角色库", "items": [_text("读不到角色库：" + e.message)]}
    packs = lib["packs"]
    pin = pinned(ext, lib.get("pack_path"))
    items = [pack_row(p, pin) for p in packs[:200] if isinstance(p, dict) and p.get("id")]
    if not items:
        items = [_text("角色库是空的。照下面的说明上传一个角色包。")]
    if pin:
        items.insert(0, _text(PINNED, "secondary"))
        footer = "点一个角色可以看详情或删除。每个角色保留最近 3 个版本；整个角色库最多 1 GiB。"
    else:
        footer = "点一个角色可以设为当前或删除。每个角色保留最近 3 个版本；整个角色库最多 1 GiB。"
    if any(isinstance(p, dict) and p.get("source") == "local" for p in packs):
        footer += "「本机目录」来自设置里的本机角色包目录。"
    return {"title": "角色库", "items": items, "footer": footer}


def help_sections(ext):
    listen = ext.settings.listen
    upload = [
        _text("App 里直接选文件上传，要等 Persona 的新版本。现在可以在一台有完整权限的设备上，把 zip 文件作为请求体发给 hub："),
        _text("POST /api/v1/extensions/avatar2d/packs?name=<文件名>.zip", "code"),
        _text("加上 &activate=1，导入后直接设为当前角色。zip 可以是做好的角色包（有 pack.json），也可以是零件："
              "底图 base.png、眼睛和嘴的零件图，加一个写着位置框的 rects.json。哪里不对会用白话说清楚、怎么改。"
              "压缩包最大 200 MB，解开后最大 300 MB。", "secondary"),
    ]
    voice = [
        _text("在「实时语音」扩展的设置里填："),
        _text("数字人服务：http://%s/launch" % listen, "code"),
        _text("数字人服务 Key：在有完整权限的设备上 GET /api/v1/extensions/avatar2d/service，填回答里的 key；"
              "也可以在 hub 这台机器上读这个扩展数据目录里的 keys/service.key。", "secondary"),
        _text("LiveKit 服务器和它的 API Key、Secret 照实时语音的说明填。两个扩展都要装在 hub 这台机器上，"
              "并且都关掉沙盒：实时语音要连到本机的 %s。" % listen, "secondary"),
        {"type": "link", "key": "docs", "title": "使用说明", "url": DOCS},
    ]
    return [{"title": "上传角色包", "items": upload}, {"title": "接到实时语音", "items": voice}]


def list_view(ext):
    engine, state = engine_section(ext)
    sections = [engine]
    if state == "ready":
        sections.append(library_section(ext))
    sections += help_sections(ext)
    view = {"title": "2D 数字人", "sections": sections, "state": ""}
    if state in ("installing", "starting"):
        view["refresh_after"] = 30
    return view


def pack_view(ext, pack_id):
    try:
        pack = ext.engine.pack(pack_id)
    except EngineError as e:
        if e.status == 404:
            return list_view(ext)
        return {"title": "角色", "state": json.dumps({"view": "pack", "pack": pack_id}),
                "sections": [{"items": [_text("读不到这个角色：" + e.message),
                                        {"type": "button", "title": "返回", "action": {"id": "back"}}]}]}
    pid = str(pack.get("id") or pack_id)
    items = [{"type": "metric", "key": "id", "label": "id", "value": pid[:200]}]
    if pack.get("version") is not None:
        items.append({"type": "metric", "key": "version", "label": "版本", "value": "第 %s 版" % pack["version"]})
    if _canvas(pack):
        items.append({"type": "metric", "key": "size", "label": "画布", "value": _canvas(pack)})
    if size_text(pack.get("bytes")):
        items.append({"type": "metric", "key": "bytes", "label": "占用", "value": size_text(pack.get("bytes"))})
    variants = pack.get("variants")
    if isinstance(variants, list) and variants:
        names = [str(v.get("label") or v.get("id")) if isinstance(v, dict) else str(v) for v in variants]
        items.append(_text("外观：" + "、".join(names)[:1000], "secondary"))
    if pack.get("source") == "local":
        items.append(_text("来自设置里的本机角色包目录，原地读取。", "secondary"))
    report = pack.get("report") if isinstance(pack.get("report"), dict) else {}
    warnings = [w for w in (report.get("warnings") or pack.get("warnings") or []) if isinstance(w, dict)]
    problems = []
    for w in warnings[:WARNINGS_SHOWN]:
        problems.append(_text("· " + str(w.get("message") or w.get("code") or "")[:1000]))
    if len(warnings) > WARNINGS_SHOWN:
        problems.append(_text("还有 %d 条提醒。" % (len(warnings) - WARNINGS_SHOWN), "secondary"))
    buttons = []
    if pack.get("source") == "local":
        # The pack_path directory itself: read in place, so there is nothing to delete or switch to here.
        buttons.append(_text("要换掉或停用它，改扩展设置里的「本机角色包目录」。", "secondary"))
    elif pack.get("active") and pinned(ext):
        # The library's selection, waiting while the local directory is in use; the engine keeps it, so no delete.
        buttons.append(_text("这是角色库里选中的角色。" + PINNED, "secondary"))
    elif pack.get("active"):
        buttons.append(_text("这是当前角色。要删除它，先把别的角色设为当前。", "secondary"))
    else:
        if pinned(ext):
            buttons.append(_text(PINNED, "secondary"))
        else:
            buttons.append({"type": "button", "key": "activate", "title": "设为当前",
                            "action": {"id": "activate:" + short(pid)}})
        buttons.append({"type": "button", "key": "delete", "title": "删除这个角色", "role": "destructive",
                        "action": {"id": "delete:" + short(pid),
                                   "confirm": "删除「%s」和它保留的所有版本？删除后不能恢复。" % str(pack.get("label") or pid)[:200]}})
    buttons.append({"type": "button", "key": "back", "title": "返回", "action": {"id": "back"}})
    sections = [{"title": "角色", "items": items}]
    if problems:
        sections.append({"title": "提醒（可以照常使用）", "items": problems})
    sections.append({"items": buttons})
    return {"title": str(pack.get("label") or pid)[:200], "sections": sections,
            "state": json.dumps({"view": "pack", "pack": pid}, ensure_ascii=False)}


def _state(params):
    try:
        doc = json.loads(params.get("state") or "{}")
    except ValueError:
        return {}
    return doc if isinstance(doc, dict) else {}


def render(ext, params):
    st = _state(params)
    if st.get("view") == "pack" and isinstance(st.get("pack"), str) and ext.ready():
        return pack_view(ext, st["pack"])
    return list_view(ext)


def _resolve(ext, h):
    for p in ext.engine.packs(versions=False):
        if isinstance(p, dict) and isinstance(p.get("id"), str) and short(p["id"]) == h:
            return p["id"]
    return None


def action(ext, params):
    """ui.action: {view, toast?}."""
    act = str(params.get("action") or "")
    verb, _, arg = act.partition(":")
    if verb == "retry":
        ext.retry()
        return {"view": list_view(ext), "toast": "开始重新安装依赖。"}
    if verb not in ("open", "activate", "delete") or not ext.ready():
        return {"view": list_view(ext)}
    try:
        pid = _resolve(ext, arg) if arg else None
    except EngineError as e:
        return {"view": list_view(ext), "toast": e.message}
    if pid is None:
        return {"view": list_view(ext), "toast": "这个角色已经不在角色库里了。"}
    if verb == "open":
        return {"view": pack_view(ext, pid)}
    if verb == "activate" and pinned(ext):
        return {"view": pack_view(ext, pid), "toast": PINNED}
    try:
        if verb == "activate":
            ext.engine.activate(pid)
            return {"view": pack_view(ext, pid), "toast": "已设为当前角色，下一通电话开始用。"}
        ext.engine.delete(pid)
        return {"view": list_view(ext), "toast": "已删除。"}
    except EngineError as e:
        return {"view": pack_view(ext, pid), "toast": e.message}
