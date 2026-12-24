"""Resolve workflow arguments in the target checkout. Never writes to it."""
import json
import re
import subprocess
import sys
from pathlib import Path


def resolve(args):
    root = Path(subprocess.check_output(
        ["git", "rev-parse", "--show-toplevel"], text=True
    ).rstrip("\n")).resolve()
    selectors = [a for a in args if a.startswith("map:")]
    if len(selectors) > 1:
        raise ValueError("supply one map: selector")
    folder = root
    selector = selectors[0] if selectors else None
    if selector:
        for part in selector[4:].split("/"):
            if not re.fullmatch(r"[A-Za-z0-9_-][A-Za-z0-9_.-]*", part):
                raise ValueError("invalid map component")
            folder /= part
            if folder.is_symlink() or not folder.is_dir() or (folder / ".git").exists():
                raise ValueError("expected an existing directory in this worktree")
            if folder.name not in {p.name for p in folder.parent.iterdir()}:
                raise ValueError("map name must match case")
        for token in args:
            if token != selector and token.endswith("ROADMAP.md"):
                if token not in ("ROADMAP.md", selector[4:] + "/ROADMAP.md"):
                    raise ValueError("conflicting roadmap path")
        for name in ("ROADMAP.md", "ROADMAP.state.json", "PRD.md", ".progress",
                     "docs", "full-auto-exit.md"):
            if (folder / name).is_symlink():
                raise ValueError("symlinked workflow path")
        if not (folder / "ROADMAP.md").is_file():
            raise ValueError("missing selected ROADMAP.md")
    return dict(repo=str(root), scope=str(folder), selector=selector,
                arguments=[a for a in args if not a.startswith("map:")])


if __name__ == "__main__":
    try:
        print(json.dumps(resolve(sys.argv[1:])))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"Cannot select roadmap. {error}")
