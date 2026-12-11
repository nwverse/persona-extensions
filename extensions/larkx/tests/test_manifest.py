import json
import unittest
from pathlib import Path


class ManifestTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        path = Path(__file__).resolve().parents[1] / "persona-extension.json"
        cls.manifest = json.loads(path.read_text(encoding="utf-8"))

    def test_persona_floor_supports_configuration_sections(self):
        requirement = self.manifest["engines"].get("persona", "")
        self.assertRegex(requirement, r"\A>=[0-9]{12}\Z")
        self.assertGreaterEqual(int(requirement[2:]), 202611250000)

    def test_every_configuration_property_has_the_expected_section(self):
        properties = self.manifest["configuration"]["properties"]
        actual = {name: field.get("section") for name, field in properties.items()}
        expected = {
            "region": "connection",
            "triage_rules": "inbox",
            "agent_prefix": "channel",
            "agent_command_threads": "channel",
            "inbox_triage_chats": "inbox",
            "agent_reply_suffix": "channel",
            "agent_mention": "channel",
            "agent_group_topics": "channel",
            "agent_reply_in_thread": "channel",
            "agent_quoted_reply_target": "channel",
            "command_hooks": "advanced",
            "command_hook_url": "advanced",
            "command_hook_context": "advanced",
            "command_hook_quote": "advanced",
            "message_retention_days": "advanced",
        }
        self.assertEqual(actual, expected)
