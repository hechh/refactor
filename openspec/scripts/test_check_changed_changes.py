from __future__ import annotations

import contextlib
import io
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock


SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import check_changed_changes as changed


class ChangeNameSelectionTests(unittest.TestCase):
    def test_selects_only_active_change_directories(self) -> None:
        paths = [
            "openspec/changes/alpha/proposal.md",
            "openspec/changes/alpha/design.md",
            "openspec/changes/beta/tasks.md",
            "openspec/changes/archive/2025-01-01-old/proposal.md",
            "openspec/specs/alpha/spec.md",
            "openspec/changes/README.md",
            "docs/openspec/changes/gamma/proposal.md",
        ]
        self.assertEqual(changed.changed_change_names(paths), ["alpha", "beta"])

    def test_validation_commands_target_the_changed_directory(self) -> None:
        repo_root = Path("/workspace/repo")
        commands = changed.validation_commands(repo_root, "alpha")
        self.assertEqual(commands[0][0], sys.executable)
        self.assertEqual(commands[0][3], str(changed.CHECK_WORKFLOW))
        self.assertEqual(
            commands[0][4:],
            ["--change-dir", str(repo_root / "openspec" / "changes" / "alpha")],
        )
        self.assertEqual(
            commands[1],
            ["openspec", "validate", "alpha", "--strict", "--no-interactive"],
        )


class ChangedPathsGitTests(unittest.TestCase):
    def setUp(self) -> None:
        self._temp = tempfile.TemporaryDirectory(prefix="changed-changes-test-")
        self.root = Path(self._temp.name) / "repo"
        self.root.mkdir()
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "Case Tester")
        self.git("config", "user.email", "case@example.invalid")
        self.git("config", "core.autocrlf", "false")
        self.git("config", "commit.gpgsign", "false")

    def tearDown(self) -> None:
        self._temp.cleanup()

    def git(self, *args: str) -> subprocess.CompletedProcess[str]:
        result = subprocess.run(
            ["git", *args],
            cwd=self.root,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
        )
        if result.returncode != 0:
            self.fail(f"git {' '.join(args)} failed: {result.stderr}")
        return result

    def write(self, relative: str, content: str) -> None:
        target = self.root / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8", newline="\n")

    def commit(self, message: str) -> None:
        self.git("add", "-A")
        self.git("commit", "-q", "-m", message)

    def test_merge_base_excludes_advances_on_base_branch(self) -> None:
        self.write("README.md", "base\n")
        self.write("openspec/changes/base-only/proposal.md", "base\n")
        self.commit("base")
        self.git("checkout", "-q", "-b", "feature")
        self.write("openspec/changes/feature-only/proposal.md", "feature\n")
        self.commit("feature")
        feature = self.git("rev-parse", "HEAD").stdout.strip()

        self.git("checkout", "-q", "main")
        self.write("openspec/changes/main-advanced/proposal.md", "main advance\n")
        self.commit("main advance")
        main_tip = self.git("rev-parse", "HEAD").stdout.strip()

        paths = changed.changed_paths(self.root, main_tip, feature)
        self.assertIn("openspec/changes/feature-only/proposal.md", paths)
        self.assertNotIn("openspec/changes/main-advanced/proposal.md", paths)
        self.assertEqual(changed.changed_change_names(paths), ["feature-only"])

    def test_deleted_file_still_selects_its_active_change(self) -> None:
        self.write("openspec/changes/demo/proposal.md", "demo\n")
        self.write("openspec/changes/demo/old.md", "old\n")
        self.commit("base")
        base = self.git("rev-parse", "HEAD").stdout.strip()
        self.git("rm", "-q", "openspec/changes/demo/old.md")
        self.commit("remove one file")
        head = self.git("rev-parse", "HEAD").stdout.strip()

        paths = changed.changed_paths(self.root, base, head)
        self.assertIn("openspec/changes/demo/old.md", paths)
        self.assertEqual(changed.changed_change_names(paths), ["demo"])

    def test_main_skips_when_no_active_change_changed(self) -> None:
        self.write("README.md", "base\n")
        self.commit("base")
        head = self.git("rev-parse", "HEAD").stdout.strip()
        with contextlib.redirect_stdout(io.StringIO()):
            result = changed.main(
                ["--base", head, "--head", head, "--repo-root", str(self.root)]
            )
        self.assertEqual(result, 0)

    def test_main_validates_changed_active_change(self) -> None:
        self.write("README.md", "base\n")
        self.commit("base")
        self.write("openspec/changes/demo/proposal.md", "demo\n")
        self.commit("change")
        called = []

        def fake_commands(repo_root: Path, name: str):
            called.append(name)
            return [[sys.executable, "-c", "pass"]]

        with mock.patch.object(
            changed, "validation_commands", side_effect=fake_commands
        ), contextlib.redirect_stdout(io.StringIO()):
            result = changed.main(
                ["--base", "HEAD^", "--head", "HEAD", "--repo-root", str(self.root)]
            )
        self.assertEqual(result, 0)
        self.assertEqual(called, ["demo"])

    def test_main_returns_failure_when_validation_fails(self) -> None:
        self.write("README.md", "base\n")
        self.commit("base")
        self.write("openspec/changes/demo/proposal.md", "demo\n")
        self.commit("change")
        error_output = io.StringIO()
        with mock.patch.object(
            changed,
            "validation_commands",
            return_value=[[sys.executable, "-c", "raise SystemExit(1)"]],
        ), contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(error_output):
            result = changed.main(
                ["--base", "HEAD^", "--head", "HEAD", "--repo-root", str(self.root)]
            )
        self.assertEqual(result, 1)
        self.assertIn("Failed OpenSpec changes: demo", error_output.getvalue())


if __name__ == "__main__":
    unittest.main()
