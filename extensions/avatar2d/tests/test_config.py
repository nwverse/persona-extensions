"""Settings validation and settings.check, including the standard-library pre-check of a local pack directory."""
import json
import os
import unittest
from unittest import mock

import support
from avatar2d import config
from avatar2d.main import Extension, load_manifest


class ParseTest(unittest.TestCase):
    def test_defaults(self):
        self.assertEqual(config.parse({}), config.Settings("", "127.0.0.1:18790", 4, "auto"))
        self.assertEqual(config.parse(None), config.Settings())
        self.assertEqual(config.parse({"pack_path": None, "max_sessions": None, "quality": None}), config.Settings())

    def test_listen_is_loopback_only(self):
        self.assertEqual(config.parse_listen("localhost:18800"), "127.0.0.1:18800")
        self.assertEqual(config.parse_listen(" 127.0.0.1:65535 "), "127.0.0.1:65535")
        for bad in ("0.0.0.0:18790", "192.0.2.10:18790", "127.0.0.2:18790", "127.0.0.1:80", "127.0.0.1:1023",
                    "127.0.0.1:99999", "127.0.0.1:", "http://127.0.0.1:18790", 18790):
            with self.assertRaises(config.ConfigError, msg=repr(bad)):
                config.parse_listen(bad)

    def test_a_loopback_address_with_a_bad_port_gets_the_port_sentence(self):
        for bad in ("127.0.0.1:80", "localhost:1023", "127.0.0.1:0", "127.0.0.1:99999"):
            with self.assertRaises(config.ConfigError, msg=bad) as cm:
                config.parse_listen(bad)
            self.assertIn("1024 到 65535", str(cm.exception), bad)
        for bad in ("0.0.0.0:80", "127.0.0.2:18790", "127.0.0.1:"):
            with self.assertRaises(config.ConfigError, msg=bad) as cm:
                config.parse_listen(bad)
            self.assertIn("本机环回地址", str(cm.exception), bad)

    def test_other_fields(self):
        s = config.parse({"pack_path": " /srv/packs/one ", "max_sessions": 8, "quality": "720"})
        self.assertEqual((s.pack_path, s.max_sessions, s.quality), ("/srv/packs/one", 8, "720"))
        for bad in ({"pack_path": "relative/dir"}, {"pack_path": 3}, {"max_sessions": 0}, {"max_sessions": 9},
                    {"max_sessions": True}, {"max_sessions": 2.5}, {"quality": "1080"}):
            with self.assertRaises(config.ConfigError, msg=repr(bad)):
                config.parse(bad)


class PackDirTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.pack = os.path.join(self.tmp, "pack")
        os.mkdir(self.pack)

    def write(self, doc, name="pack.json"):
        with open(os.path.join(self.pack, name), "w", encoding="utf-8") as f:
            f.write(doc if isinstance(doc, str) else json.dumps(doc))

    def problems(self, path=None):
        return config.precheck_pack_dir(path or self.pack)

    def test_a_pack_passes(self):
        self.write({"format": "rig2d-pack", "version": 1, "id": "geo"})
        self.assertEqual(self.problems(), [])

    def test_plain_problems(self):
        self.assertIn("找不到这个目录", self.problems(os.path.join(self.tmp, "missing"))[0])
        self.write("x", name="file.txt")
        self.assertIn("不是一个目录", self.problems(os.path.join(self.pack, "file.txt"))[0])
        self.assertIn("没有 pack.json", self.problems()[0])
        self.write("{not json")
        self.assertIn("不是有效的 JSON", self.problems()[0])
        self.write({"format": "other"})
        self.assertIn("rig2d-pack", self.problems()[0])
        self.write({"format": "rig2d-pack", "version": 2})
        self.assertIn("格式版本是 2", self.problems()[0])

    def test_pack_json_must_be_a_regular_file(self):
        target = os.path.join(self.tmp, "elsewhere.json")
        with open(target, "w") as f:
            json.dump({"format": "rig2d-pack", "version": 1}, f)
        os.symlink(target, os.path.join(self.pack, "pack.json"))
        self.assertIn("普通文件", self.problems()[0])

    def test_size_limits(self):
        self.write({"format": "rig2d-pack", "version": 1})
        for i in range(5):
            self.write("x", name="f%d.png" % i)
        with mock.patch.object(config, "PACK_FILES_MOST", 3):
            self.assertIn("太大", self.problems()[0])


class FakeSup:
    def __init__(self, problem=None):
        self.problem = problem
        self.checked = []

    def check_pack(self, path):
        self.checked.append(path)
        return self.problem


class SettingsCheckTest(unittest.TestCase):
    def setUp(self):
        self.tmp = support.short_tempdir(self)
        self.ext = Extension(load_manifest(support.ROOT), root=support.ROOT)
        self.ext.sup = FakeSup()

    def check(self, cfg):
        return self.ext.handle("settings.check", {"config": cfg, "secrets": {}})

    def test_ok_and_refusals(self):
        self.assertEqual(self.check({"listen": "127.0.0.1:18790", "max_sessions": 4, "quality": "auto"}), {"ok": True})
        bad = self.check({"listen": "0.0.0.0:18790"})
        self.assertFalse(bad["ok"])
        self.assertLessEqual(len(bad["error"]), 300)
        self.assertFalse(self.check({"pack_path": os.path.join(self.tmp, "nope")})["ok"])
        self.assertEqual(self.ext.sup.checked, [])  # the engine is asked only after the pre-check passes

    def test_engine_check_runs_after_the_precheck(self):
        pack = os.path.join(self.tmp, "p")
        os.mkdir(pack)
        with open(os.path.join(pack, "pack.json"), "w") as f:
            json.dump({"format": "rig2d-pack", "version": 1}, f)
        self.assertEqual(self.check({"pack_path": pack}), {"ok": True})
        self.ext.sup.problem = "嘴型『A』那张图打不开。"
        res = self.check({"pack_path": pack})
        self.assertEqual(res, {"ok": False, "error": "本机角色包目录：嘴型『A』那张图打不开。"})
        self.assertEqual(self.ext.sup.checked, [pack, pack])


if __name__ == "__main__":
    unittest.main()
