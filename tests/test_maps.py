import concurrent.futures
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
SKILLS = ROOT / ".agents/skills"
RESOLVER = SKILLS / "ndx-dev-full-auto/scripts/resolve_map.py"


class TestMaps(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name).resolve()
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)
        for relative in (".", "sleepi", "sub/folder"):
            folder = self.root / relative
            folder.mkdir(parents=True, exist_ok=True)
            (folder / "ROADMAP.md").write_text("# P00\n")

    def call(self, *args):
        return subprocess.run([sys.executable, str(RESOLVER), *args],
                              cwd=self.root / "sleepi", capture_output=True, text=True)

    def test_default(self):
        out = json.loads(self.call("from", "P03").stdout)
        self.assertEqual(out["scope"], str(self.root))
        self.assertEqual(out["arguments"], ["from", "P03"])

    def test_parallel(self):
        def select(path):
            return json.loads(self.call("from", "map:" + path, "P03").stdout)
        paths = ["sleepi", "sub/folder"]
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            for path, result in zip(paths, pool.map(select, paths)):
                self.assertEqual(result["scope"], str(self.root / path))
                self.assertEqual(result["arguments"], ["from", "P03"])
                self.assertEqual(result["selector"], "map:" + path)

    def test_reject_without_fallback(self):
        (self.root / "alias").symlink_to(self.root / "sleepi")
        for value in ("", ".", "..", "missing", "/sleepi", "sub", "alias",
                      "sub/../sleepi", "sub//folder", "sleepi/", "C:\\temp", ".git"):
            with self.subTest(value=value):
                self.assertNotEqual(self.call("map:" + value).returncode, 0)
        self.assertNotEqual(self.call("map:sleepi", "map:sleepi").returncode, 0)
        self.assertNotEqual(self.call("map:sleepi", "in", "sub/folder/ROADMAP.md").returncode, 0)
        (self.root / "sleepi/ROADMAP.state.json").symlink_to(self.root / "ROADMAP.md")
        self.assertNotEqual(self.call("map:sleepi").returncode, 0)
        (self.root / "sub/.git").mkdir()
        self.assertNotEqual(self.call("map:sub/folder").returncode, 0)

    def test_scope_in_every_skill(self):
        contract = (ROOT / "AGENTS.md").read_text().split("## Start or resume")[0]
        contract = contract[contract.index("## Select the roadmap"):].strip()
        files = list(SKILLS.glob("*/SKILL.md")) + list(ROOT.glob(".claude/skills/*/SKILL.md"))
        self.assertGreaterEqual(len(files), 8)
        for file in files:
            self.assertIn(contract, file.read_text(), str(file))
