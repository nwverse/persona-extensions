"""Plain-language problems for pack imports and the pack library (rig2d.store).

Every problem the store reports is a dict P = {"code": str, "message": str, "file": str | None}:

- `code` is a stable machine name (tests, UI grouping, the assistant's skill);
- `message` is one or two short sentences in Simplified Chinese for the owner that say what is wrong, what happens
  because of it, and how to fix it, for example "眼睛图是 200×80，位置框是 180×80，两者要一样大。改图，或把
  rects.json 里的框改成 200×80。". The assistant repeats these sentences as they are, so they avoid technical words
  where a plain one exists;
- `file` names the file inside the upload the problem is about (a path relative to the zip root), or None.

Errors block an import, warnings do not. The store builds problems with `problem(code, ...)` for the checks it does
itself, and with `explain(exc, ...)` for the one-line English errors of rig2d.pack (PackError) and rig2d.importer
(ImportFailure). Those messages have a fixed shape ("<file> (<field>): image is 60x48, expected 64x48 (the rect's
w x h)", "pack.json: <field>: expected <what>, got <value>", ...); `explain` recognises each shape and turns it into
the plain message, and anything it does not recognise becomes the generic "unknown" problem that carries the technical
line (with local paths removed). When the exceptions carry structured attributes (`code`, `file`, `field`,
`expected`, `got`), those are preferred over parsing.

This module is stdlib-only so it can be imported without the engine's dependencies.
"""
from __future__ import annotations

import json
import re
from typing import Any, Iterable

MiB = 1024 * 1024

# Avatar controls v1 expressions and their plain names.
EXPRESSION_NAMES = {"smile": "笑", "surprised": "惊讶", "thinking": "思考", "blink": "眨眼", "nod": "点头",
                    "tilt": "歪头", "eyes_wide": "睁大眼"}
EYE_STATE_NAMES = {"open": "睁眼", "half": "半睁", "closed": "闭眼", "wide": "睁大眼", "smile": "笑眼"}
PART_NAMES = {"eyes": "眼睛", "mouth": "嘴", "brows": "眉毛", "overlays": "叠加图", "iris": "眼珠"}

# Message templates. Facts are filled with str.format; literal braces are doubled.
MESSAGES: dict[str, str] = {
    # ---- the upload and the zip
    "too_big": "这个压缩包有 {got}，超过 {limit} 上限。去掉用不到的图片，或把 PNG 压缩一下再传。",
    "too_big_stream": "这个压缩包超过 {limit} 上限。去掉用不到的图片，或把 PNG 压缩一下再传。",
    "unpacked_too_big": "压缩包解开后有 {got}，超过 {limit} 上限。去掉用不到的图片，或把 PNG 压缩一下再传。",
    "too_many_files": "压缩包里有 {got} 个文件，超过 {limit} 个的上限。只放角色要用到的图片和位置文件。",
    "too_many_entries": "压缩包里有 {got} 多个文件，超过 {limit} 个的上限。只放角色要用到的图片和位置文件。",
    "too_many_pixels": "图片加起来太大：全部解开约要 {got} 内存，导入时最多只能用 {limit}（引擎和通话共用的内存有限），"
                       "没有导入。{fix}",
    "zip_index_too_big": "压缩包的文件目录有 {got}，大得不正常（上限 {limit}）：压缩包可能坏了，或者塞了太多文件，为了安全没有导入。"
                         "重新打包，只放角色要用到的文件。",
    "not_zip": "这个文件不是 zip 压缩包，或者已经损坏，打不开。请重新打包成 zip 再传。",
    "empty_upload": "没有收到文件内容（0 字节）。请重新上传。",
    "upload_incomplete": "文件还没传完：缺第 {missing} 块。把缺的部分补传，或重新上传。",
    "upload_mismatch": "收到的文件和原文件对不上（{what}），可能传输中断了。请重新上传。",
    "encrypted": "压缩包设了密码，打不开。请不加密码重新打包。",
    "unsafe_path": "压缩包里有指向包外的路径或链接（../ 或软链接），为了安全没有导入。（{file}）",
    "symlink": "压缩包里有指向包外的路径或链接（../ 或软链接），为了安全没有导入。（{file}）",
    "special_file": "压缩包里有特殊文件（不是普通的文件或文件夹），为了安全没有导入。（{file}）",
    "duplicate": "压缩包里有两个同名的文件或文件夹（只差大小写也算同名），为了安全没有导入。删掉一个再打包。（{file}）",
    "zip_corrupt": "压缩包里的 {file} 解不开：压缩包坏了，或者里面记录的大小和实际内容对不上。为了安全没有导入，请重新打包。",
    "disk_full": "hub 的磁盘空间不够解开这个压缩包（需要约 {need}，只剩 {free}）。先清理 hub 上的空间再试。",
    "too_many_imports": "已经有 {got} 个导入在等确认。先确认或放弃之前的导入，再传新的。",
    # ---- what kind of upload this is
    "not_a_pack": "没认出这是角色包：压缩包里没有 pack.json，也没找到零件图。至少需要：一张底图，睁眼/半睁/闭眼 3 张眼睛，"
                  "X/A/I/U/E/O 6 张嘴。",
    "missing_rects": "找到了零件图，但没有位置文件 rects.json，不知道眼睛和嘴该贴在哪。加一个 rects.json，例如 "
                     "{{\"eyes\": [x, y, 宽, 高], \"mouth\": [x, y, 宽, 高]}}。",
    "too_deep": "{file} 放得太深了：要放在压缩包的最外层，或最外层的一个文件夹里。重新打包。",
    "several_packs": "压缩包里有好几个角色（{names}），一次只能导入一个。每个角色单独打一个 zip。",
    "missing_base": "少了底图（base.png）。所有零件都是贴在底图上的，没有它画不出来。",
    "missing_eyes": "缺眼睛图：{missing}。眨眼至少要睁眼、半睁、闭眼 3 张。",
    "missing_mouth": "缺嘴型图：{missing}。说话至少要 X/A/I/U/E/O 6 张嘴。",
    "missing_brows": "rects.json 里写了眉毛的位置，但没找到眉毛图（brows_<状态>.png）。放进眉毛图，或删掉 rects.json 里的 brows。",
    "missing_overlay": "叠加图「{name}」没有图片（overlay_{name}.png）。放进这张图，或删掉 rects.json 里的这一项。",
    "missing_file": "{where} 里写了 {file}，可是压缩包里没有这个文件。把图放进去，或改正 {where} 里的文件名。",
    "both_names": "同一个零件有两张图：{files}。只留一张。",
    "name_case": "{where} 里写的是 {got}，压缩包里的文件叫 {actual}，两者只差大小写或写法。文件名要一模一样："
                 "改 {where}，或改文件名，再重新打包。",
    # ---- images
    "unreadable_png": "{what}那张图打不开：可能不是 PNG，或者文件坏了（{file}）。",
    "image_too_big": "{what} {got} 太大（每边最大 {limit}）。把图缩小再导入。",
    "sprite_size": "{what}是 {got}，位置框是 {expected}，两者要一样大。改图，或把 {where} 里的框改成 {got}。",
    "sprite_size_layer": "{what}是 {got}，位置框是 {expected}，两者要一样大（也可以导出成和底图一样大的 {canvas} 整张图层）。"
                         "改图，或把 {where} 里的框改成 {got}。",
    "iris_too_big": "{what}是 {got}，比眼睛的位置框 {expected} 还大。把眼珠图裁成眼珠本身的大小。",
    "iris_layers": "眼珠图层里有 {n} 个大小不一样的眼珠（{sizes}）。每只眼睛要画同样大小的眼珠，或者只导出一个。",
    "base_size": "{what}是 {got}，和画布 {expected} 不一样大。所有底图要一样大。",
    "transparent_part": "{what}全是透明的，什么也画不出来。检查导出的图层是不是空的。",
    "empty_mask": "{what}全是黑的或透明的，这块区域不会动。检查遮罩图。",
    "canvas_odd": "底图是 {got}，宽和高都要是偶数（视频编码的要求）。把底图裁掉或补上 1 像素。",
    "canvas_too_small": "底图{dim}只有 {got} 像素，太小了（每边至少 {limit} 像素）。",
    "canvas_too_big": "底图{dim}有 {got} 像素，比引擎目前能直接用的 {limit} 大。先把整套图缩到最长边 {limit} 以内再导入。",
    # ---- positions (rects)
    "rect_outside": "{part}的位置框超出了底图：{detail}改 {where} 里的框，让它整个落在底图里。",
    "rect_invalid": "{part}的位置框要写成 [x, y, 宽, 高] 四个整数，现在是 {got}。",
    "rect_missing": "{where} 里没有{part}的位置框。加上 \"{key}\": [x, y, 宽, 高]，或者把{part}的每张图都导出成和底图一样大的整张图层。",
    "size_mismatch": "rects.json 里写的画布大小 {got} 和底图 {expected} 不一样。删掉 rects.json 里的 size，或改成 {expected_list}。",
    # ---- the description files
    "bad_json": "{file} 不是有效的 JSON（{detail}）。用文本编辑器检查逗号、引号和括号。",
    "text_too_big": "{file} 有 {got}，太大了（最多 {limit}），不像是正常的描述文件，为了安全没有导入。检查是不是放错了文件。",
    "bad_field": "{file} 里的「{field}」写得不对：应该是 {expected}，现在是 {got}。",
    "missing_field": "{file} 里的「{field}」少了必填项「{key}」。",
    "unknown_key": "{file} 里的「{field}」有不认识的一项「{key}」。检查拼写，或删掉它。",
    "wrong_format": "pack.json 不是这个引擎的角色包格式（format 要是 \"rig2d-pack\"，version 要是 1）。",
    "invalid_id": "角色 id {got} 不能用：只能用字母、数字和 _ . : -，以字母或数字开头，最长 128 个字符。",
    "sums_mismatch": "SHA256SUMS 里记的校验和和文件对不上：有文件在打包后被改过或损坏了。重新导出角色包，或删掉 SHA256SUMS 再打包。",
    "unknown": "导入时遇到了没预料到的问题，没有导入。技术信息：{detail}",
    # ---- library (commit, delete, switch)
    "library_full": "角色库已经用了 {used}，加上这个 {add} 会超过 {limit} 上限。先删掉用不到的角色或旧版本。",
    "unknown_import": "找不到这次导入（暂存只保留 24 小时，可能已经清掉了）。请重新上传。",
    "import_not_ready": "这次导入还没有通过校验，不能入库。",
    "unknown_pack": "库里没有角色「{pack}」{version}。",
    "active_delete": "「{label}」是当前角色，不能删除。先把别的角色设为当前，再删。",
    "local_not_stored": "本机路径的角色没有存在库里，删不掉。要停用它，就把设置里的角色包路径清空。",
    "unknown_variant": "角色「{pack}」没有外观「{variant}」。可选：{variants}。",
    "id_taken": "库里已经有角色「{pack}」。换一个 id，或者作为新版本导入。",
    "bad_request": "{detail}",
    # ---- the local pack path setting
    "local_relative": "角色包路径要写完整路径（以 / 开头）。",
    "local_missing": "设置里的角色包路径不存在。检查路径有没有写错。",
    "local_not_dir": "设置里的角色包路径不是文件夹。要填角色包所在的文件夹（里面有 pack.json）。",
    "local_parts": "这个文件夹是零件文件夹（有 rects.json，没有 pack.json），不能直接当角色包用。先把它打成 zip 导入。",
    "local_not_pack": "这个文件夹里没有 pack.json，不是角色包。",
    "local_too_many_files": "这个文件夹里的文件超过 {limit} 个，不像是一个角色包。角色包路径要指向角色包自己的文件夹。",
    # ---- warnings
    "no_alpha": "{what}没有透明背景，贴上去会是一块方框。建议导出成带透明的 PNG。",
    "expressions": "这个角色会声明的表情：{yes}。不会声明：{no}。助手发来不会声明的表情时会被忽略。",
    "scaled_copy": "底图 {got}，最长边超过 {limit}：通话时用按通话画面裁剪缩小的工作副本，原图照样保存；准备工作副本会慢一些、占内存多一些。",
    "eye_bounds": "{state}图和睁眼图的位置差了约 {px} 像素，眨眼时可能跳一下。让几张眼睛图里眼睛的位置和大小对齐。",
    "unused_files": "压缩包里有 {count} 张图片没有被 pack.json 用到，没有存进库（例如 {file}）。",
    "library_tight": "角色库已经用了 {used}，加上这个 {add} 会超过 {limit} 上限；作为新版本导入时删掉的旧版本如果腾不出足够的空间，"
                     "就入不了库。先删掉用不到的角色或旧版本更稳妥。",
    "library_near_full": "角色库已经用了 {used}，快到 {limit} 上限了。删掉用不到的角色或旧版本可以腾出空间。",
    "pruned": "每个角色只保留最近 {keep} 个版本：旧的{versions}已删除。",
}

# How to fix an upload whose images need too much memory to decode (the "fix" fact of too_many_pixels).
MEMORY_FIXES = {
    "16bit": "其中 {file} 等 {n} 张是 16 位颜色的 PNG，解开时要多占好几倍内存：把它们导出成 8 位 PNG 再导入。",
    "16bit_one": "其中 {file} 是 16 位颜色的 PNG，解开时要多占好几倍内存：把它导出成 8 位 PNG 再导入。",
    "parts": "把整张画布大小的零件图裁成各自位置框的大小，或把图缩小一些。",
    "pack": "把整套图缩小一些（例如缩到最长边 2048 以内）再导入。",
}


def memory_fix(kind: str, **facts: Any) -> str:
    """The fix sentence of too_many_pixels: "16bit" (with file, n), "parts" or "pack"."""
    if kind == "16bit" and facts.get("n") == 1:
        kind = "16bit_one"
    return MEMORY_FIXES.get(kind, MEMORY_FIXES["pack"]).format_map(_Facts(facts))


# What each expression needs from the art, by upload kind ("parts" names files, "pack" names pack.json entries).
EXPRESSION_NEEDS = {
    "parts": {
        "smile": "笑眼、笑嘴或脸红的图：eyes_smile.png、mouth_smile.png、overlay_blush.png 任一张",
        "surprised": "睁大眼图或扬眉图：eyes_wide.png 或 brows_up.png",
        "eyes_wide": "睁大眼图或扬眉图：eyes_wide.png 或 brows_up.png",
    },
    "pack": {
        "smile": "pack.json 的 expressions 里的 smile，或笑眼/笑嘴/脸红的图",
        "surprised": "pack.json 的 expressions 里的 surprised，或睁大眼（eyes 的 wide）/扬眉（brows 的 up）图",
        "eyes_wide": "pack.json 的 expressions 里的 eyes_wide，或睁大眼（eyes 的 wide）/扬眉（brows 的 up）图",
    },
}


# ------------------------------------------------------------------------------------------------------ formatting

def size_text(n: int | float) -> str:
    """Byte counts for messages: "312 MB", "1.5 MB", "380 KB", "1 GB" (binary units)."""
    if n < MiB:
        return f"{max(1, round(n / 1024))} KB"
    mb = n / MiB
    if mb >= 1000:
        gb = mb / 1024
        return f"{gb:.0f} GB" if abs(gb - round(gb)) < 0.05 else f"{gb:.1f} GB"
    return f"{mb:.1f} MB" if mb < 10 else f"{mb:.0f} MB"


def dims(w: Any, h: Any) -> str:
    return f"{w}×{h}"


def problem(code: str, file: str | None = None, **facts: Any) -> dict:
    """Builds a problem from the template of `code` (unknown codes fall back to the "unknown" template)."""
    template = MESSAGES.get(code)
    if template is None:
        template, facts = MESSAGES["unknown"], {"detail": facts.get("detail", code)}
    facts.setdefault("file", file or "")
    if facts.get("field") == "(top level)":  # the loaders' label for the whole file
        facts["field"] = "最外层"
    try:
        message = template.format_map(_Facts(facts))
    except (IndexError, ValueError):  # a malformed fact must never hide the problem itself
        message = template.split("{")[0].rstrip("：:（(") + "。"
    return {"code": code, "message": message, "file": file}


class _Facts(dict):
    """Template facts; a fact the caller did not give shows as "…" instead of failing."""

    def __missing__(self, key: str) -> str:
        return "…"


def join_names(names: Iterable[str]) -> str:
    return "、".join(names)


def expression_list(names: Iterable[str]) -> str:
    return join_names(EXPRESSION_NAMES.get(n, n) for n in names)


# -------------------------------------------------------------------------------------------- describing a field

_EYE_STATE_RE = re.compile(r"(?:^|\.)eyes\d*(?:\[\d+\])?(?:\.states)?\.(?P<state>[A-Za-z0-9_-]+)$")


def _eye_state(state: str) -> str:
    return EYE_STATE_NAMES.get(state, f"眼睛『{state}』")


def describe_field(field: str) -> str:
    """Plain name of the image a pack.json / RECTS.json field refers to, as a short phrase without "图" where the
    sentence adds it: "parts.mouth.shapes.A" -> "嘴型『A』", "parts.eyes[0].states.open" -> "睁眼", "--base" -> "底图".
    Use image_name() for "...的图" forms."""
    f = field.strip()
    variant = ""
    m = re.match(r"^variants\[(\d+)\]\.(?:parts\.)?(.*)$", f)
    if m:
        if m.group(2) == "base":
            return "外观（变体）的底图"
        variant, f = "外观（变体）的", m.group(2)
    if f.startswith("parts."):
        f = f[len("parts."):]
    if f in ("--base", "base"):
        return "底图"
    if ".iris" in f or f.startswith("iris"):
        if ".clip" in f:
            return variant + "眼珠范围图"
        if ".over" in f:
            return variant + "眼珠上层图"
        return variant + "眼珠图"
    m = re.search(r"(?:^|\.)mouth(?:\.shapes)?\.([A-Za-z0-9_-]+)$", f)
    if m:
        return f"{variant}嘴型『{m.group(1)}』"
    m = re.search(r"(?:^|\.)brows(?:\.states)?\.([A-Za-z0-9_-]+)$", f)
    if m:
        return f"{variant}眉毛『{m.group(1)}』"
    m = re.search(r"(?:^|\.)overlays\.([A-Za-z0-9_-]+)(?:\.image)?$", f)
    if m:
        return f"{variant}叠加图『{m.group(1)}』"
    m = _EYE_STATE_RE.search(f)
    if m:
        return variant + _eye_state(m.group("state"))
    m = re.search(r"rig\.regions\.([A-Za-z0-9_-]+)\.mask$", f)
    if m:
        return f"遮罩图（{m.group(1)}）"
    return variant + "图片"


def describe_file(rel: str) -> str:
    """Plain name of an uploaded image by its file name (both importer naming forms): "sprites/mouth_A.png" ->
    "嘴型『A』", "eyes/open.png" -> "睁眼", "base.png" -> "底图"; anything else -> "图片 <name>"."""
    segs = rel.split("/")
    name = segs[-1]
    stem = name[:-4] if name.lower().endswith(".png") else name
    parent = segs[-2] if len(segs) > 1 else ""
    if stem == "base" or stem.endswith("_base"):
        return "底图"
    m = re.match(r"^(eyes\d*|mouth|brows|overlay)_(.+)$", stem)
    kind, item = (m.group(1), m.group(2)) if m else (parent, stem)
    if kind.startswith("eyes"):
        if item.startswith(("iris", "clip", "over")):
            return describe_field(f"eyes.iris.{item.split('_', 1)[0]}")
        return _eye_state(item)
    if kind == "mouth":
        return f"嘴型『{item}』"
    if kind == "brows":
        return f"眉毛『{item}』"
    if kind in ("overlay", "overlays"):
        return f"叠加图『{item}』"
    return f"图片 {name}"


def image_name(phrase: str) -> str:
    """"嘴型『A』" -> "嘴型『A』的图", "睁眼" -> "睁眼图", phrases that already say 图 stay as they are."""
    if "图" in phrase:
        return phrase
    return phrase + ("的图" if phrase.endswith(("』", "）")) else "图")


def describe_part(field: str) -> tuple[str, str]:
    """(plain part name, RECTS.json key) of a rect field: "parts.mouth.rect" -> ("嘴", "mouth")."""
    f = re.sub(r"^parts\.", "", field.strip())
    m = re.match(r"^overlays\.([A-Za-z0-9_-]+)", f)
    if m:
        return f"叠加图『{m.group(1)}』", f"overlays.{m.group(1)}"
    for key, name in (("eyes", "眼睛"), ("mouth", "嘴"), ("brows", "眉毛")):
        if f.startswith(key):
            return name, key
    return "零件", f.rsplit(".", 1)[0]


def rect_detail(got: Any, canvas: tuple[int, int]) -> str | None:
    """What is wrong with a rect [x, y, w, h] on a W x H canvas, in plain words (None if it is not 4 integers)."""
    if not (isinstance(got, list) and len(got) == 4 and all(isinstance(c, int) and not isinstance(c, bool)
                                                              for c in got)):
        return None
    x, y, w, h = got
    cw, ch = canvas
    parts = []
    if w < 1 or h < 1:
        parts.append(f"框的宽和高至少要 1 像素，现在是 {dims(w, h)}。")
    if x < 0 or y < 0:
        parts.append(f"框的左上角在 ({x}, {y})，坐标不能是负数。")
    if x + w > cw:
        parts.append(f"框的右边到了 {x + w} 像素，可底图只有 {cw} 宽。")
    if y + h > ch:
        parts.append(f"框的下边到了 {y + h} 像素，可底图只有 {ch} 高。")
    return "".join(parts) or None


def _parse_json(text: str) -> Any:
    try:
        return json.loads(text)
    except ValueError:
        return text


# ------------------------------------------------------------------------------------------- explaining errors

# "<file> (<field>): <rest>" as written by rig2d.pack and rig2d.importer; the field never has spaces or brackets
# other than [n], so the last " (field): " in the line is the separator even when the file name has parentheses.
_WHERE = re.compile(r"^(?P<file>.*) \((?P<field>[A-Za-z0-9_.\[\]-]+)\): (?P<rest>.*)$")


class _Ctx:
    """How file names in an error map back to the upload.

    kind: "pack" | "parts" | "local". scrub: local directory prefixes to remove (longest first). prefix: the folder
    of pack.json / rects.json inside the zip ("" or "folder/")."""

    def __init__(self, kind: str, scrub: Iterable[str], prefix: str):
        self.kind = kind
        self.scrub = sorted({s.rstrip("/") for s in scrub if s and s.rstrip("/")}, key=len, reverse=True)
        self.prefix = prefix
        self.where = "rects.json" if kind == "parts" else "pack.json"

    def clean(self, text: str) -> str:
        """Removes local directory prefixes from a message (paths become relative to the upload)."""
        for root in self.scrub:
            text = text.replace(root + "/", "").replace(root, ".")
        return text

    def file(self, name: str | None) -> str | None:
        """A file name from an error as a path inside the upload (None when it has no counterpart there)."""
        if not name:
            return None
        name = name.strip()
        for root in self.scrub:
            if name.startswith(root + "/"):
                return name[len(root) + 1:]
        if name.startswith("/"):
            return name.rsplit("/", 1)[-1]  # never show a local path we did not expect
        if name == "RECTS.json":
            return self.prefix + "rects.json"
        if self.kind == "parts":
            # the importer's own pack.json is written from rects.json; its image names are not the uploaded ones
            return self.prefix + "rects.json" if name == "pack.json" else None
        return self.prefix + name

    def base_file(self) -> str | None:
        """The file that decides the canvas size."""
        return self.prefix + "base.png" if self.kind == "parts" else self.file("pack.json")


def _structured(exc: BaseException, ctx: _Ctx) -> dict | None:
    """Problems from exceptions that carry attributes (the proposed structured PackError/ImportFailure)."""
    code = getattr(exc, "code", None)
    if not isinstance(code, str) or code not in MESSAGES:
        return None
    facts = {k: getattr(exc, k) for k in ("field", "expected", "got", "key") if getattr(exc, k, None) is not None}
    file = ctx.file(getattr(exc, "file", None))
    facts.setdefault("what", image_name(describe_field(str(facts.get("field", "")))))
    facts.setdefault("where", ctx.where)
    p = problem(code, file, **facts)
    return p if not p["message"].endswith("技术信息：") else None


def explain(exc: BaseException, kind: str = "pack", scrub: Iterable[str] = (), prefix: str = "") -> dict:
    """Turns a PackError / ImportFailure (or any exception) into a plain problem.

    kind: "pack" (a ready pack.json pack), "parts" (built from parts + rects.json) or "local" (the pack_path setting).
    scrub: local directories whose prefix is removed from file names. prefix: the pack root inside the zip.
    """
    line = " ".join(str(exc).split())
    if line.startswith("the built pack is invalid: "):  # the importer's own pack.json: same checks as a pack's
        line = line[len("the built pack is invalid: "):]
    ctx = _Ctx(kind, scrub, prefix)
    p = _structured(exc, ctx)
    if p is not None:
        return p
    p = _explain_line(line, ctx)
    if p is None:
        detail = ctx.clean(line) or type(exc).__name__
        p = problem("unknown", None, detail=detail)
    return p


def _explain_line(line: str, ctx: _Ctx) -> dict | None:
    where = ctx.where
    pj = ctx.file("pack.json")
    rj = ctx.file("RECTS.json")

    # ---- SHA256SUMS
    if line.startswith("SHA256SUMS:"):
        m = re.match(r"^SHA256SUMS: (.+?) (?:is not listed|changed since import)", line)
        return problem("sums_mismatch", ctx.file(m.group(1)) if m else ctx.file("SHA256SUMS"))

    # ---- whole-file problems
    m = re.match(r"^pack\.json: invalid JSON: (.*)$", line)
    if m:
        return problem("bad_json", pj, detail=_json_detail(m.group(1)))
    m = re.search(r"invalid JSON in RECTS\.json: (.*)$", line)
    if m:
        return problem("bad_json", rj, detail=_json_detail(m.group(1)))
    if re.match(r"^pack\.json: (format|version): expected", line):
        return problem("wrong_format", pj)
    if re.search(r": no pack\.json \(not a pack directory\)$", line):
        return problem("not_a_pack")
    m = re.search(r"RECTS\.json must be a JSON object$", line)
    if m:
        return problem("bad_json", rj, detail="最外层要是 {...} 对象")

    # ---- pack.json fields
    m = re.match(r"^pack\.json: (?P<field>.+?): missing required key '(?P<key>.+)'$", line)
    if m:
        return problem("missing_field", pj, field=m.group("field"), key=m.group("key"))
    m = re.match(r"^pack\.json: (?P<field>.+?): missing required (?P<names>.+?) \(required: .+\)$", line)
    if m:
        names = [n.strip() for n in m.group("names").split(",")]
        if ".eyes" in m.group("field") or m.group("field").startswith("eyes"):
            return problem("missing_eyes", pj, missing=join_names(
                f"{EYE_STATE_NAMES.get(n, n)}（{n}）" for n in names))
        if "mouth" in m.group("field"):
            return problem("missing_mouth", pj, missing=join_names(f"嘴型『{n}』" for n in names))
        return problem("missing_field", pj, field=m.group("field"), key=join_names(names))
    m = re.match(r"^pack\.json: (?P<field>.+?): expected (?P<expected>.+), got (?P<got>.*)$", line)
    if m:
        return _field_problem(m.group("field"), m.group("expected"), m.group("got"), pj, ctx)

    # ---- RECTS.json fields (importer)
    m = re.match(r"^RECTS\.json: (?P<field>.+?): expected \[x, y, w, h\] \(integers\) inside the (?P<w>\d+)x(?P<h>\d+) "
                 r"canvas, got (?P<got>.*)$", line)
    if m:
        return _rect_problem(m.group("field"), _parse_json(m.group("got")), (int(m.group("w")), int(m.group("h"))),
                             rj, ctx)
    m = re.match(r"^RECTS\.json: size: (?P<got>.+) but .+ is (?P<w>\d+)x(?P<h>\d+)$", line)
    if m:
        w, h = int(m.group("w")), int(m.group("h"))
        return problem("size_mismatch", rj, got=m.group("got"), expected=dims(w, h), expected_list=f"[{w}, {h}]")
    m = re.match(r"^RECTS\.json: (?P<field>.+?): missing \(needed unless", line)
    if m:
        part, key = describe_part(m.group("field"))
        return problem("rect_missing", rj, where=where, part=part, key=key)
    m = re.match(r"^RECTS\.json: (?P<field>.+?): unknown key '(?P<key>.+?)'", line)
    if m:
        return problem("unknown_key", rj, field=m.group("field"), key=m.group("key"))
    m = re.match(r"^RECTS\.json: (?P<field>.+?): expected (?P<expected>.+?), got (?P<got>.*)$", line)
    if m:
        return problem("bad_field", rj, field=m.group("field"), expected=_plain_expected(m.group("expected")),
                       got=m.group("got"))

    # ---- missing sprites (importer)
    m = re.search(r": missing eye sprites for (?P<name>\S+): (?P<files>.+?) \(or ", line)
    if m:
        files = [f.strip() for f in m.group("files").split(",")]
        return problem("missing_eyes", None, missing=join_names(
            f"{EYE_STATE_NAMES.get(_state_of(f), _state_of(f))}（{f}）" for f in files))
    m = re.search(r": missing mouth sprites: (?P<files>.+?) \(or ", line)
    if m:
        files = [f.strip() for f in m.group("files").split(",")]
        return problem("missing_mouth", None, missing=join_names(f"嘴型『{_state_of(f)}』（{f}）" for f in files))
    if re.search(r"RECTS\.json has brows but no brows_<state>\.png", line):
        return problem("missing_brows", rj)
    m = re.search(r": overlay '(?P<name>[^']+)' has no image", line)
    if m:
        return problem("missing_overlay", rj, name=m.group("name"))
    m = re.match(r"^(?P<root>.*): both (?P<a>\S+) and (?P<b>\S+) exist for ", line)
    if m:
        a, b = (ctx.file(f"{m.group('root')}/{m.group(k)}") or m.group(k) for k in ("a", "b"))
        return problem("both_names", a, files=f"{a} 和 {b}")
    m = re.match(r"^(?:RECTS\.json: )?(?P<field>[A-Za-z0-9_.\[\]-]+): every sprite of the part is fully transparent$",
                 line)
    if m:
        part, _ = describe_part(m.group("field"))
        return problem("transparent_part", None, what=f"{part}的每张图都")

    # ---- "<file> (<field>): ..." problems with one image
    m = _WHERE.match(line)
    if m:
        return _image_problem(m.group("file"), m.group("field"), m.group("rest"), ctx)
    return None


def _state_of(filename: str) -> str:
    """"eyes_half.png" -> "half", "mouth_O.png" -> "O"."""
    stem = filename.rsplit("/", 1)[-1]
    stem = stem[:-4] if stem.lower().endswith(".png") else stem
    return stem.split("_", 1)[1] if "_" in stem else stem


def _json_detail(text: str) -> str:
    m = re.search(r"line (\d+) column (\d+)", text)
    return f"第 {m.group(1)} 行第 {m.group(2)} 列附近" if m else "格式不对"


def _field_problem(field: str, expected: str, got: str, file: str | None, ctx: _Ctx) -> dict:
    m = re.search(r"inside the (\d+)x(\d+) canvas", expected)
    if m and (field.endswith(".rect") or field == "rect"):
        return _rect_problem(field, _parse_json(got), (int(m.group(1)), int(m.group(2))), file, ctx)
    if field == "size" and "even" in expected:
        size = _parse_json(got)
        return problem("canvas_odd", ctx.base_file(),
                       got=dims(*size) if isinstance(size, list) and len(size) == 2 else got)
    m = re.match(r"^size\[(\d)\]", field)
    if m:
        rng = re.search(r"in \[(\d+), (\d+)\]", expected)
        value = _parse_json(got)
        dim = "的宽" if m.group(1) == "0" else "的高"
        if rng and isinstance(value, int) and not isinstance(value, bool):
            lo, hi = int(rng.group(1)), int(rng.group(2))
            if value > hi:
                return problem("canvas_too_big", ctx.base_file(), dim=dim, got=value, limit=hi)
            if value < lo:
                return problem("canvas_too_small", ctx.base_file(), dim=dim, got=value, limit=lo)
    if "relative path" in expected and (".." in got or got.strip('"').startswith(("/", "\\")) or ":" in got):
        return problem("unsafe_path", file)
    if field == "id":
        return problem("invalid_id", file, got=got)
    m = re.match(r"^only the keys \[.*\]$", expected)
    if m:
        return problem("unknown_key", file, field=field.rsplit(" key", 1)[0], key=got.strip('"'))
    return problem("bad_field", file, field=field, expected=_plain_expected(expected), got=got)


# Common "expected ..." phrases of the loader and importer in plain words (others are shown as they are).
_EXPECTED = [
    (r"^an object$", "一个 {{...}} 对象"),
    (r"^an object \{.*\}$", "一个 {{...}} 对象"),
    (r"^a non-empty object \{name: path\}$", "{{名字: 文件}} 对象，至少一项"),
    (r"^a string$", "文字"),
    (r"^a number$", "数字"),
    (r"^a list$", "列表 [...]"),
    (r"^an integer in \[(-?\d+), (-?\d+)\]$", "{0} 到 {1} 的整数"),
    (r"^a number in \[(-?[\d.]+), (-?[\d.]+)\]$", "{0} 到 {1} 的数"),
    (r"^\[r, g, b\] with integers 0\.\.255$", "[红, 绿, 蓝]，每个是 0 到 255 的整数"),
    (r"^a relative path to a \.png file.*$", "PNG 文件的相对路径"),
    (r"^a file name \(a string\)$", "文件名"),
    (r"^\[x, y\] canvas coordinates$", "画布上的点 [x, y]"),
]


def _plain_expected(expected: str) -> str:
    for pattern, text in _EXPECTED:
        m = re.match(pattern, expected)
        if m:
            return text.format(*m.groups())
    return expected


def _rect_problem(field: str, got: Any, canvas: tuple[int, int], file: str | None, ctx: _Ctx) -> dict:
    part, _ = describe_part(field)
    detail = rect_detail(got, canvas)
    if detail is None:
        return problem("rect_invalid", file, part=part, got=json.dumps(got, ensure_ascii=False)
                       if not isinstance(got, str) else got)
    return problem("rect_outside", file, part=part, detail=detail, where=ctx.where)


def _image_problem(file: str, field: str, rest: str, ctx: _Ctx) -> dict | None:
    f = ctx.file(file)
    phrase = describe_field(field)
    if phrase.endswith("图片") and f:
        phrase = describe_file(f)
    what = image_name(phrase)
    m = re.match(r"^image is (?P<gw>\d+)x(?P<gh>\d+), expected (?P<most>at most )?(?P<ew>\d+)x(?P<eh>\d+) "
                 r"\((?P<why>[^)]*)\)(?: or (?P<cw>\d+)x(?P<ch>\d+) \(a full-canvas layer\))?$", rest)
    if m:
        got, expected = dims(m.group("gw"), m.group("gh")), dims(m.group("ew"), m.group("eh"))
        if m.group("why").startswith("the canvas"):
            return problem("base_size", f, what=what, got=got, expected=expected)
        if m.group("most"):
            return problem("iris_too_big", f, what=what, got=got, expected=expected)
        if m.group("cw"):
            return problem("sprite_size_layer", f, what=what, got=got, expected=expected, where=ctx.where,
                           canvas=dims(m.group("cw"), m.group("ch")))
        return problem("sprite_size", f, what=what, got=got, expected=expected, where=ctx.where)
    if re.match(r"^(not a PNG file|cannot decode PNG|unsupported PNG)", rest):
        return problem("unreadable_png", f, what=phrase)
    m = re.match(r"^cannot read \((?P<why>.*)\)$", rest)
    if m:
        if "No such file" in m.group("why") or "not found" in m.group("why").lower():
            return problem("missing_file", f, where=ctx.where)
        return problem("unreadable_png", f, what=phrase)
    if rest.startswith("resolves outside the pack directory"):
        return problem("unsafe_path", f)
    if rest.startswith("the mask is empty"):
        return problem("empty_mask", f, what=what)
    if rest.startswith("the iris layer is fully transparent"):
        return problem("transparent_part", f, what=what)
    m = re.match(r"^the iris layer holds (?P<n>\d+) drawings of different sizes \((?P<sizes>[^)]*)\)", rest)
    if m:
        return problem("iris_layers", f, n=m.group("n"), sizes=m.group("sizes").replace("x", "×"))
    m = re.match(r"^image is (?P<gw>\d+)x(?P<gh>\d+), expected the iris itself \(at most the eye rect's "
                 r"(?P<ew>\d+)x(?P<eh>\d+)\)", rest)
    if m:
        return problem("iris_too_big", f, what=what, got=dims(m.group("gw"), m.group("gh")),
                       expected=dims(m.group("ew"), m.group("eh")))
    return None
