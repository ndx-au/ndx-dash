"""Check the delegation contract shared by coordinator and phase executor."""

from pathlib import Path
import unittest

SKILLS = Path(__file__).resolve().parents[1] / ".agents/skills"
AUTO = (SKILLS / "ndx-dev-full-auto/SKILL.md").read_text()
EXEC = (SKILLS / "ndx-phase-exec/SKILL.md").read_text()


class TestFullAuto(unittest.TestCase):
    def test_explicit_scoped_delegation(self):
        self.assertIn("disable-model-invocation: true", AUTO.split("---", 2)[1])
        delegation = AUTO.split("## Delegation for this run")[1].split("## 1.")[0]
        for rule in ("explicit invocation", "selected roadmap run", "Do not ask again",
                     "max_depth = 1", "root coordinator spawns each fresh agent",
                     "unavailable tool", "explicit denial", "Never substitute self-review"):
            with self.subTest(rule=rule):
                self.assertIn(rule, delegation)

    def test_unmapped_phase_returns_to_root(self):
        guard = EXEC.split("**Built workslices check:**")[1].split("## 2.")[0]
        delegated, standalone = guard.split("For standalone execution")
        self.assertIn("COMPOSITION_REQUIRED", delegated)
        self.assertNotIn("ask the user", delegated)
        self.assertIn("ask the user", standalone)
        self.assertIn("COMPOSITION_REQUIRED", AUTO)
        self.assertIn("Preserve the pass count", AUTO)
