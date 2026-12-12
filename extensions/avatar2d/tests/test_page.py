"""The page (ui.render / ui.action): the view's shape within the hub's limits, in every state, and the actions."""
import json
import os
import unittest

import support
from avatar2d import config, page
from test_tools import FakeExt, start_fake_engine

# UI-version-1 components and the fields each requires (the SDK's view.schema.json).
REQUIRED = {"text": ("text",), "metric": ("label", "value"), "progress": ("label", "ratio"), "row": ("title",),
            "button": ("title", "action"), "link": ("title", "url"), "divider": ()}
TONES = ("neutral", "positive", "caution", "danger")
STYLES = ("body", "secondary", "caption", "code", "title", "headline")


def check_view(test, view):
    """Holds a view to what the hub enforces: known items with their fields, tones, https links, string and item
    limits, unique keys, a string state of at most 16 KB."""
    test.assertIsInstance(view, dict)
    test.assertIsInstance(view["sections"], list)
    test.assertIsInstance(view.get("state", ""), str)
    test.assertLessEqual(len(view.get("state", "").encode()), 16 * 1024)
    if "refresh_after" in view:
        test.assertGreaterEqual(view["refresh_after"], 30)
    count, keys = 0, set()

    def strings(value):
        if isinstance(value, str):
            test.assertLessEqual(len(value), 2000)
        elif isinstance(value, dict):
            for v in value.values():
                strings(v)
        elif isinstance(value, list):
            for v in value:
                strings(v)

    strings(view)
    for section in view["sections"]:
        test.assertLessEqual(set(section), {"title", "footer", "items"})
        for item in section["items"]:
            count += 1
            kind = item["type"]
            test.assertIn(kind, REQUIRED)
            for field in REQUIRED[kind]:
                test.assertIn(field, item, "%s needs %s" % (kind, field))
            if "tone" in item:
                test.assertIn(item["tone"], TONES)
            if "badge" in item:
                test.assertIn(item["badge"].get("tone", "neutral"), TONES)
                test.assertTrue(item["badge"]["text"])
            if "style" in item:
                test.assertIn(item["style"], STYLES)
            if kind == "link":
                test.assertTrue(item["url"].startswith("https://"))
            if kind == "progress":
                test.assertTrue(0 <= item["ratio"] <= 1)
            if "action" in item:
                test.assertTrue(1 <= len(item["action"]["id"]) <= 128)
            if "key" in item:
                test.assertNotIn(item["key"], keys)
                keys.add(item["key"])
    test.assertLessEqual(count, 300)
    return view


def texts(view):
    out = []
    for s in view["sections"]:
        out += [s.get("title", ""), s.get("footer", "")]
        for i in s["items"]:
            out += [str(i.get(k, "")) for k in ("text", "label", "value", "title", "subtitle")]
    return "\n".join(out)


def find(view, kind, **match):
    for s in view["sections"]:
        for i in s["items"]:
            if i["type"] == kind and all(i.get(k) == v for k, v in match.items()):
                return i
    return None


RENDER = {"contribution": "packs", "state": "", "placement": "extension_page", "size": "full", "ui_version": 3}


class PageStatesTest(unittest.TestCase):
    def setUp(self):
        self.none = os.path.join(support.short_tempdir(self), "none.sock")

    def test_quality_text_names_both_sizes(self):
        auto = config.Settings()
        st = {"quality": {"pick": 512, "sizes": {"448x768": {"render_ms": 2.5}}}}
        self.assertEqual(page._quality_text(st, auto), "竖屏 448×768，方形 512 · 每秒 25 帧（方形大小自动）")
        self.assertEqual(page._quality_text({"quality": {"pick": 720}}, config.Settings(quality="720")),
                         "方形 720 · 每秒 25 帧")
        self.assertEqual(page._quality_text({}, auto), "自动")

    def test_installing_shows_progress_and_refreshes(self):
        ext = FakeExt(self.none, "installing", {"state": "installing", "phase": "downloading", "done": 4,
                                                "total": 16, "message": "正在安装数字人引擎的依赖（约 130 MB）：4/16。"})
        view = check_view(self, page.render(ext, dict(RENDER)))
        self.assertEqual(find(view, "progress")["ratio"], 0.25)
        self.assertEqual(view["refresh_after"], 30)
        self.assertIn("正在安装依赖", texts(view))
        self.assertIsNone(find(view, "button", title="重试"))
        self.assertIn("http://127.0.0.1:18790/launch", texts(view))  # how to connect the voice extension
        self.assertIn("POST /api/v1/extensions/avatar2d/packs", texts(view))

    def test_error_offers_retry(self):
        ext = FakeExt(self.none, "error", {"state": "error", "phase": "failed", "message": "pip 没装上依赖。"})
        view = check_view(self, page.render(ext, dict(RENDER)))
        self.assertIn("pip 没装上依赖", texts(view))
        button = find(view, "button", title="重试")
        res = page.action(ext, dict(RENDER, action=button["action"]["id"]))
        self.assertEqual(ext.retried, 1)
        check_view(self, res["view"])
        self.assertTrue(res["toast"])

    def test_settings_error_has_no_retry(self):
        ext = FakeExt(self.none, "error", {"state": "error", "phase": "settings", "message": "「服务地址」不对。"})
        view = check_view(self, page.render(ext, dict(RENDER)))
        self.assertIsNone(find(view, "button", title="重试"))


class PageLibraryTest(unittest.TestCase):
    def setUp(self):
        self.ext = FakeExt(start_fake_engine(self))

    def act(self, action, state=""):
        res = page.action(self.ext, dict(RENDER, action=action, state=state))
        check_view(self, res["view"])
        return res

    def test_list(self):
        view = check_view(self, page.render(self.ext, dict(RENDER)))
        self.assertNotIn("refresh_after", view)
        geo = find(view, "row", title="Geometric placeholder")
        night = find(view, "row", title="Night shapes")
        self.assertEqual(geo["badge"], {"text": "当前", "tone": "positive"})
        self.assertNotIn("badge", night)
        self.assertIn("第 2 版", geo["subtitle"])
        self.assertIn("512×512", geo["subtitle"])
        self.assertIn("3.0 MB", geo["subtitle"])
        self.assertIn("2 条提醒", night["subtitle"])
        self.assertEqual(find(view, "metric", key="calls")["value"], "0 / 4")
        self.assertEqual(find(view, "metric", key="active")["value"], "Geometric placeholder（第 2 版）")
        self.assertIn("512", find(view, "metric", key="quality")["value"])

    def test_details_activate_and_delete(self):
        view = check_view(self, page.render(self.ext, dict(RENDER)))
        night = find(view, "row", title="Night shapes")
        detail = self.act(night["action"]["id"])["view"]
        self.assertEqual(json.loads(detail["state"]), {"view": "pack", "pack": "geo-night"})
        self.assertIn("嘴型图没有透明背景", texts(detail))
        delete = find(detail, "button", key="delete")
        self.assertEqual(delete["role"], "destructive")
        self.assertIn("不能恢复", delete["action"]["confirm"])
        # A redraw with the details' state keeps the details.
        again = check_view(self, page.render(self.ext, dict(RENDER, state=detail["state"])))
        self.assertEqual(again["state"], detail["state"])
        # Make it the active one: the active pack has no delete button.
        res = self.act(find(detail, "button", key="activate")["action"]["id"], detail["state"])
        self.assertIn("已设为当前角色", res["toast"])
        self.assertIsNone(find(res["view"], "button", key="delete"))
        # The former active one can be deleted now.
        geo = find(check_view(self, page.render(self.ext, dict(RENDER))), "row", title="Geometric placeholder")
        detail = self.act(geo["action"]["id"])["view"]
        res = self.act(find(detail, "button", key="delete")["action"]["id"], detail["state"])
        self.assertEqual(res["toast"], "已删除。")
        self.assertIsNone(find(res["view"], "row", title="Geometric placeholder"))
        self.assertEqual(json.loads(res["view"]["state"] or "{}"), {})

    def test_rows_without_a_warnings_count_show_none(self):
        # An engine whose list entries carry no "warnings" (only the details have the report): no count, no error.
        row = page.pack_row({"id": "x", "label": "X", "version": 1, "bytes": 2048})
        self.assertNotIn("提醒", row["subtitle"])
        self.assertIn("2 条提醒", page.pack_row({"id": "x", "warnings": 2})["subtitle"])
        self.assertIn("1 条提醒", page.pack_row({"id": "x", "report": {"warnings": [{"code": "a"}]}})["subtitle"])

    def test_stale_and_unknown_actions(self):
        res = self.act("activate:000000000000")
        self.assertIn("不在角色库", res["toast"])
        self.assertNotIn("toast", self.act("back"))
        self.assertNotIn("toast", self.act("nonsense"))

    def test_engine_refusal_is_shown(self):
        view = check_view(self, page.render(self.ext, dict(RENDER)))
        geo = find(view, "row", title="Geometric placeholder")
        res = self.act("delete:" + geo["action"]["id"].split(":", 1)[1])
        self.assertIn("不能删除", res["toast"])  # the engine's own sentence


class PagePackPathTest(unittest.TestCase):
    """With the pack_path setting in force the engine refuses to switch packs: the page offers no 设为当前."""

    def setUp(self):
        self.ext = FakeExt(start_fake_engine(self, pack_path="/srv/packs/local"))
        self.ext.settings = config.Settings(pack_path="/srv/packs/local")

    def act(self, action, state=""):
        res = page.action(self.ext, dict(RENDER, action=action, state=state))
        check_view(self, res["view"])
        return res

    def test_library_explains_and_details_have_no_activate(self):
        view = check_view(self, page.render(self.ext, dict(RENDER)))
        self.assertIn("本机角色包目录", texts(view))
        self.assertIn("先在扩展设置里把它清空", texts(view))
        local = find(view, "row", title="Local shapes")
        self.assertEqual(local["badge"]["text"], "当前")  # in use, whatever the library has selected
        self.assertIn("本机目录", local["subtitle"])
        geo = find(view, "row", title="Geometric placeholder")
        self.assertNotIn("badge", geo)  # the library's selection waits while the directory is in use
        detail = self.act(geo["action"]["id"])["view"]
        self.assertIsNone(find(detail, "button", key="activate"))
        self.assertIsNone(find(detail, "button", key="delete"))
        self.assertIn("角色库里选中", texts(detail))
        night = find(view, "row", title="Night shapes")
        detail = self.act(night["action"]["id"])["view"]
        self.assertIsNone(find(detail, "button", key="activate"))
        self.assertIsNotNone(find(detail, "button", key="delete"))
        self.assertIn("先在扩展设置里把它清空", texts(detail))
        # A stale activate action (from a view drawn before the setting) is answered without asking the engine.
        res = self.act("activate:" + night["action"]["id"].split(":", 1)[1], detail["state"])
        self.assertIn("本机角色包目录", res["toast"])
        # The local directory's own pack: nothing to switch to or delete here.
        detail = self.act(local["action"]["id"])["view"]
        self.assertIsNone(find(detail, "button", key="activate"))
        self.assertIsNone(find(detail, "button", key="delete"))
        self.assertIn("本机角色包目录", texts(detail))


if __name__ == "__main__":
    unittest.main()
