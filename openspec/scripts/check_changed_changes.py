#!/usr/bin/env python3
"""Validate active OpenSpec change directories touched by a Git revision range.

Usage:
    python -X utf8 openspec/scripts/check_changed_changes.py --base <rev> --head <rev>

The script compares the merge base of the two revisions with the head revision,
so pull requests only select their own changes. It runs the workflow structure
check and OpenSpec strict validation for every changed active change directory.
"""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path
from typing import Iterable, List, Optional, Sequence


REPO_ROOT = Path(__file__).resolve().parents[2]
CHECK_WORKFLOW = Path(__file__).resolve().parent / "check-workflow.py"


class ScopeError(RuntimeError):
    """Raised when Git cannot resolve the requested comparison range."""


def run_git(repo_root: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", *args],
        cwd=repo_root,
        text=True,
        encoding="utf-8",
        errors="replace",
        capture_output=True,
    )


def resolve_commit(repo_root: Path, revision: str) -> str:
    result = run_git(repo_root, "rev-parse", "--verify", f"{revision}^{{commit}}")
    if result.returncode != 0:
        detail = result.stderr.strip() or result.stdout.strip() or "unknown revision"
        raise ScopeError(f"Cannot resolve Git revision {revision!r}: {detail}")
    return result.stdout.strip()


def changed_paths(repo_root: Path, base: str, head: str = "HEAD") -> List[str]:
    base_commit = resolve_commit(repo_root, base)
    head_commit = resolve_commit(repo_root, head)
    merge_base = run_git(repo_root, "merge-base", base_commit, head_commit)
    compare_from = merge_base.stdout.strip() if merge_base.returncode == 0 else base_commit
    result = run_git(
        repo_root,
        "diff",
        "--name-only",
        "-z",
        "--no-renames",
        compare_from,
        head_commit,
    )
    if result.returncode != 0:
        detail = result.stderr.strip() or result.stdout.strip() or "git diff failed"
        raise ScopeError(f"Cannot compare {base!r} with {head!r}: {detail}")
    return [path for path in result.stdout.split("\0") if path]


def changed_change_names(paths: Iterable[str]) -> List[str]:
    """Return active change names from repository-relative changed paths."""
    names = set()
    for raw_path in paths:
        parts = raw_path.replace("\\", "/").split("/")
        if len(parts) < 4:
            continue
        if parts[0] != "openspec" or parts[1] != "changes":
            continue
        name = parts[2]
        if name in {"", ".", "..", "archive"}:
            continue
        names.add(name)
    return sorted(names)


def validation_commands(repo_root: Path, change_name: str) -> List[List[str]]:
    change_dir = repo_root / "openspec" / "changes" / change_name
    return [
        [
            sys.executable,
            "-X",
            "utf8",
            str(CHECK_WORKFLOW),
            "--change-dir",
            str(change_dir),
        ],
        ["openspec", "validate", change_name, "--strict", "--no-interactive"],
    ]


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = argparse.ArgumentParser(
        description="Validate active OpenSpec change directories changed between two Git revisions."
    )
    parser.add_argument("--base", required=True, help="Base Git revision (for example origin/main).")
    parser.add_argument("--head", default="HEAD", help="Head Git revision (default: HEAD).")
    parser.add_argument(
        "--repo-root",
        default=str(REPO_ROOT),
        help="Repository root; defaults to this checkout.",
    )
    args = parser.parse_args(argv)
    repo_root = Path(args.repo_root).resolve()

    try:
        paths = changed_paths(repo_root, args.base, args.head)
    except ScopeError as error:
        print(f"✗ {error}", file=sys.stderr)
        return 2

    names = changed_change_names(paths)
    if not names:
        print("No active OpenSpec change directories were changed; skipping change validation.")
        return 0

    failed: List[str] = []
    for name in names:
        directory = repo_root / "openspec" / "changes" / name
        if not directory.is_dir():
            print(f"· Skipping removed change directory: {name}")
            continue
        print(f"== Validating changed OpenSpec change: {name} ==")
        for command in validation_commands(repo_root, name):
            try:
                result = subprocess.run(command, cwd=repo_root)
            except FileNotFoundError:
                print(
                    f"✗ Required command not found while validating {name}: {command[0]}",
                    file=sys.stderr,
                )
                return 2
            if result.returncode != 0:
                print(
                    f"✗ Validation failed for OpenSpec change {name}: {' '.join(command)}",
                    file=sys.stderr,
                )
                failed.append(name)
                break

    if failed:
        print("Failed OpenSpec changes: " + ", ".join(failed), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
