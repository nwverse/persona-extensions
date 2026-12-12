"""The manifest agrees with the program: its contributions, settings, runtime, limits and the dependency pins."""
import json
import os
import re
import stat
import unittest

import support
from avatar2d import config, page, tools

# Top-level fields a first release may use: scripts/catalog.py LEGACY_MANIFEST_FIELDS (the hub before
# nwverse/persona#14833). A new extension starts with a single top-level release, which must pass that check.
LEGACY_FIELDS = {
    "manifest_version", "id", "name", "version", "description", "publisher", "homepage",
    "engines", "runtime", "node", "activation_events", "contributes", "off_by_default",
    "depends", "exports", "extension_pack", "configuration", "secrets", "settings_check",
    "permissions", "tools", "auth", "host_integrations",
}
SOURCE_ONLY = {"tags", "icon", "replaces"}


class ManifestTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with open(os.path.join(support.ROOT, "persona-extension.json"), encoding="utf-8") as f:
            cls.m = json.load(f)

    def test_identity_and_first_release_fields(self):
        m = self.m
        self.assertEqual(m["id"], os.path.basename(support.ROOT))
        self.assertEqual(m["id"], "avatar2d")
        self.assertRegex(m["version"], r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$")
        self.assertLessEqual(set(m) - SOURCE_ONLY, LEGACY_FIELDS)
        self.assertTrue(1 <= len(m["name"]) <= 40)
        self.assertEqual(m["engines"]["extension_protocol"], 1)
        self.assertRegex(m["engines"]["persona"], r"^>=[0-9]{12}$")

    def test_runtime_launcher_and_resources(self):
        rt = self.m["runtime"]
        self.assertEqual(rt["command"], "bin/avatar2d")
        launcher = os.path.join(support.ROOT, rt["command"])
        self.assertTrue(os.stat(launcher).st_mode & stat.S_IXUSR, "the launcher must be executable")
        self.assertIs(rt["http"], True)
        self.assertLessEqual(rt["resources"]["cpu_percent"], 200)   # at most 2 cores
        self.assertLessEqual(rt["resources"]["memory_mb"], 1024)    # at most 1 GB
        self.assertEqual(self.m["activation_events"], ["on_startup"])
        self.assertIs(self.m["settings_check"], True)

    def test_contributions_match_the_program(self):
        c = self.m["contributes"]
        self.assertEqual([u["id"] for u in c["ui"]], [page.ID])
        self.assertEqual(c["ui"][0]["placement"], "extension_page")
        names = [t["id"] for t in c["mcp_tools"]]
        self.assertEqual(sorted(names), sorted(tools.TOOLS))
        for t in c["mcp_tools"]:
            self.assertTrue(t["id"].startswith("avatar2d_"))
            self.assertRegex(t["id"], r"^[a-z][a-z0-9_]{0,63}$")
            self.assertEqual(t["access"], "read")
            self.assertIs(t["agents"], True)
            self.assertEqual(t["input_schema"]["type"], "object")
            self.assertIs(t["input_schema"]["additionalProperties"], False)
            self.assertTrue(0 < len(t["description"]) <= 2000)
        self.assertEqual(set(c), {"ui", "mcp_tools"})

    def test_configuration_matches_config_py(self):
        props = self.m["configuration"]["properties"]
        self.assertEqual(set(props), {"pack_path", "listen", "max_sessions", "quality"})
        for name, field in props.items():
            self.assertNotIn("section", field, "a first release may not use configuration sections")
        defaults = {k: v["default"] for k, v in props.items()}
        s = config.parse(defaults)
        self.assertEqual(s, config.Settings())
        self.assertEqual(props["listen"]["default"], config.DEFAULT_LISTEN)
        self.assertEqual(props["max_sessions"]["default"], config.DEFAULT_MAX_SESSIONS)
        self.assertEqual(props["max_sessions"]["maximum"], config.MAX_SESSIONS_MOST)
        self.assertEqual(tuple(o["const"] for o in props["quality"]["oneOf"]), config.QUALITIES)
        pattern = re.compile(props["listen"]["pattern"])
        for ok in ("127.0.0.1:18790", "localhost:20000"):
            self.assertTrue(pattern.search(ok))
            config.parse_listen(ok)
        for bad in ("0.0.0.0:18790", "192.0.2.10:18790", "127.0.0.1", "[::1]:18790", "example.com:18790"):
            self.assertFalse(pattern.search(bad), bad)
            with self.assertRaises(config.ConfigError):
                config.parse_listen(bad)
        # The form lets a loopback address with any port through, so settings.check can name the port range.
        self.assertTrue(pattern.search("127.0.0.1:80"))
        with self.assertRaisesRegex(config.ConfigError, "1024 到 65535"):
            config.parse_listen("127.0.0.1:80")

    def test_network_is_pypi_only(self):
        self.assertEqual(self.m["permissions"], {"network": ["pypi.org", "files.pythonhosted.org"]})
        self.assertNotIn("secrets", self.m)

    def test_icon_is_a_square_png_in_assets(self):
        path = os.path.join(support.ROOT, self.m["icon"])
        with open(path, "rb") as f:
            head = f.read(24)
        self.assertEqual(head[:8], b"\x89PNG\r\n\x1a\n")
        width, height = int.from_bytes(head[16:20], "big"), int.from_bytes(head[20:24], "big")
        self.assertEqual((width, height), (512, 512))
        self.assertTrue(os.path.isfile(os.path.join(support.ROOT, "assets", "LICENSE")))


class RequirementsTest(unittest.TestCase):
    """requirements.txt is a complete hash lock: every line pinned with ==, every package with hashes."""

    def setUp(self):
        with open(os.path.join(support.ROOT, "requirements.txt"), encoding="utf-8") as f:
            self.text = f.read()

    def entries(self):
        out, current = {}, None
        for line in self.text.splitlines():
            if not line.strip() or line.startswith("#"):
                continue
            if line.startswith(" "):
                self.assertRegex(line.strip().rstrip("\\").strip(), r"^--hash=sha256:[0-9a-f]{64}$")
                out[current].append(line)
                continue
            m = re.match(r'^([a-z0-9][a-z0-9-]*)==([0-9][^ ;]*)( ; python_version [<>=!]+ "3\.\d+")? \\$', line)
            self.assertIsNotNone(m, line)
            current = m.group(1)
            self.assertNotIn(current, out, "a package listed twice: " + current)
            out[current] = []
        return out

    def test_pinned_with_hashes(self):
        entries = self.entries()
        for name, hashes in entries.items():
            self.assertTrue(hashes, name + " has no hashes")
        for name, version in (("livekit", "1.2.1"), ("numpy", "2.2.6"), ("opencv-python-headless", "5.1.0.95"),
                              ("aiohttp", "3.14.5")):
            self.assertIn("%s==%s" % (name, version), self.text)
        self.assertNotIn("livekit-agents", entries)
        for dep in ("protobuf", "types-protobuf", "aiofiles", "aiohappyeyeballs", "aiosignal", "attrs", "frozenlist",
                    "multidict", "propcache", "yarl", "idna", "async-timeout", "typing-extensions"):
            self.assertIn(dep, entries)

    def test_header_floors_match_the_installer_message(self):
        # tools/pin.py writes the floors into the header; deps.py names them when pip finds no wheel for the hub.
        from avatar2d import deps
        header = " ".join(l[1:].strip() for l in self.text.splitlines() if l.startswith("#"))
        self.assertIn("macOS %s or later" % deps.MACOS_LEAST, header)
        self.assertIn("glibc %s or later" % deps.GLIBC_LEAST, header)
        self.assertIn("macOS %s" % deps.MACOS_LEAST, deps.PLATFORMS_TEXT)
        self.assertIn("glibc %s" % deps.GLIBC_LEAST, deps.PLATFORMS_TEXT)

    def test_progress_count_follows_the_markers(self):
        from avatar2d.deps import expected_packages
        n = len(self.entries())
        self.assertEqual(expected_packages(self.text, (3, 10)), n)
        self.assertEqual(expected_packages(self.text, (3, 11)), n - 1)   # async-timeout is 3.10 only
        self.assertEqual(expected_packages(self.text, (3, 13)), n - 2)   # typing-extensions below 3.13


if __name__ == "__main__":
    unittest.main()
