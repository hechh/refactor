from __future__ import annotations

import json
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Dict, Sequence


REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPT = REPO_ROOT / "openspec" / "scripts" / "sdd_candidate.py"
TREE_ID_RE = re.compile(r"^tree:(?:[0-9a-f]{40}|[0-9a-f]{64})$")


def task_document(files: Sequence[str]) -> str:
    file_lines = "\n".join(files)
    return f"""# fixture

<!-- plan-format: v3 -->
<!-- change-type: governance -->

### Task 1.1: 候选工具案例

**Files:**
{file_lines}
- Test: 无

**规范条款：**
- 不适用（治理任务）

**Interfaces:**
- Consumes: 无
- Produces: 无

- [ ] **Step 0: 写前读规**
- [ ] **Step 1: 实现**
- [ ] **Step 2: 定向验证**
- [ ] **Step 3: 独立复核**
- [ ] **Step 4: 提交**
"""


class SddCandidateCase(unittest.TestCase):
    def setUp(self) -> None:
        self._temp = tempfile.TemporaryDirectory(prefix="sdd-candidate-case-")
        self.root = Path(self._temp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "Case Tester")
        self.git("config", "user.email", "case@example.invalid")
        self.git("config", "core.autocrlf", "false")
        self.git("config", "commit.gpgsign", "false")
        self.write("src/a.txt", "a-base\n")
        self.write("src/b.txt", "b-base\n")
        self.write("other/unrelated.txt", "unrelated-base\n")
        self.write("other/keep.txt", "keep-base\n")
        self.write(
            "openspec/changes/demo/tasks.md",
            task_document(
                [
                    "- Modify: `src/a.txt`",
                    "- Delete: `src/b.txt`",
                    "- Create: `src/new file.txt`",
                ]
            ),
        )
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "base")
        self.base = self.git("rev-parse", "HEAD").stdout.strip()
        self.write("src/a.txt", "a-reviewed\n")
        (self.repo / "src" / "b.txt").unlink()
        self.write("src/new file.txt", "new-untracked-内容\n")
        self.git("rm", "-q", "other/unrelated.txt")
        self.write("other/keep.txt", "keep-unstaged\n")
        self.write("other/outside.txt", "outside-untracked\n")

    def tearDown(self) -> None:
        self._temp.cleanup()

    def git(self, *args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
        result = subprocess.run(
            ["git", *args],
            cwd=self.repo,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
        )
        if check and result.returncode != 0:
            self.fail(f"git {' '.join(args)} failed: {result.stderr}")
        return result

    def write(self, relative: str, content: str) -> None:
        target = self.repo / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content, encoding="utf-8", newline="\n")

    def run_tool(self, *args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [sys.executable, "-X", "utf8", str(SCRIPT), *args],
            cwd=self.repo,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
        )

    def snapshot(self) -> Dict[str, str]:
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
            "--json",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        self.assertRegex(data["candidate"], TREE_ID_RE)
        return data

    def candidate_content(self, tree: str, relative: str) -> str:
        shown = self.git("show", f"{tree}:{relative}", check=False)
        self.assertEqual(shown.returncode, 0, shown.stderr)
        return shown.stdout

    def create_commit(self, paths: Sequence[str], message: str) -> str:
        self.git("add", "--intent-to-add", "--", *paths)
        self.git("commit", "--only", "-q", "-m", message, "--", *paths)
        return self.git("rev-parse", "HEAD").stdout.strip()

    def test_snapshot_includes_only_task_scope_and_preserves_real_state(self) -> None:
        status_before = self.git("status", "--porcelain=v1").stdout
        head_before = self.git("rev-parse", "HEAD").stdout
        snapshot = self.snapshot()
        tree = snapshot["candidate"].split(":", 1)[1]
        manifest = json.loads(Path(snapshot["manifest"]).read_text(encoding="utf-8"))

        self.assertEqual(
            set(manifest["declared_paths"]),
            {"src/a.txt", "src/b.txt", "src/new file.txt"},
        )
        self.assertEqual(
            set(manifest["changed_paths"]),
            {"src/a.txt", "src/b.txt", "src/new file.txt"},
        )
        self.assertEqual(set(manifest["entries"]), {"src/a.txt", "src/new file.txt"})
        self.assertEqual(self.candidate_content(tree, "src/a.txt"), "a-reviewed\n")
        self.assertEqual(self.candidate_content(tree, "src/new file.txt"), "new-untracked-内容\n")
        self.assertNotEqual(self.git("cat-file", "-e", f"{tree}:src/b.txt", check=False).returncode, 0)
        self.assertEqual(self.candidate_content(tree, "other/unrelated.txt"), "unrelated-base\n")
        self.assertEqual(self.candidate_content(tree, "other/keep.txt"), "keep-base\n")
        self.assertNotEqual(self.git("cat-file", "-e", f"{tree}:other/outside.txt", check=False).returncode, 0)

        self.assertEqual(self.git("rev-parse", "HEAD").stdout, head_before)
        self.assertEqual(self.git("status", "--porcelain=v1").stdout, status_before)
        staged = self.git("diff", "--cached", "--name-only").stdout.splitlines()
        self.assertEqual(staged, ["other/unrelated.txt"])
        self.assertEqual(
            (Path(snapshot["snapshot"]) / "src" / "a.txt").read_text(encoding="utf-8"),
            "a-reviewed\n",
        )
        self.assertEqual(
            (Path(snapshot["snapshot"]) / "src" / "new file.txt").read_text(encoding="utf-8"),
            "new-untracked-内容\n",
        )
        self.assertFalse((Path(snapshot["snapshot"]) / "src" / "b.txt").exists())
        review = Path(snapshot["review"]).read_text(encoding="utf-8")
        self.assertIn(snapshot["candidate"], review)
        self.assertIn("new-untracked-内容", review)

    def test_candidate_identity_is_stable_and_changes_with_payload(self) -> None:
        first = self.snapshot()
        second = self.snapshot()
        self.assertEqual(first["candidate"], second["candidate"])
        self.write("other/keep.txt", "unrelated-change-after-snapshot\n")
        still_same = self.snapshot()
        self.assertEqual(first["candidate"], still_same["candidate"])
        self.write("src/new file.txt", "changed-between-reviews\n")
        third = self.snapshot()
        self.assertNotEqual(first["candidate"], third["candidate"])
        self.assertEqual(
            self.candidate_content(third["candidate"].split(":", 1)[1], "src/new file.txt"),
            "changed-between-reviews\n",
        )

    def test_snapshot_requires_declared_files_to_exist(self) -> None:
        (self.repo / "src" / "new file.txt").unlink()
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("src/new file.txt", result.stderr)

    def test_snapshot_rejects_missing_modify_target_instead_of_treating_it_as_delete(self) -> None:
        (self.repo / "src" / "a.txt").unlink()
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Modify 声明的文件在工作树缺失", result.stderr)
        self.assertIn("src/a.txt", result.stderr)

    def test_snapshot_rejects_delete_target_that_still_exists(self) -> None:
        self.write("src/b.txt", "b-forgot-to-delete\n")
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Delete 声明的文件仍存在", result.stderr)
        self.assertIn("src/b.txt", result.stderr)

    def test_snapshot_supports_rename_with_source_removed_and_target_present(self) -> None:
        (self.repo / "src" / "a.txt").replace(self.repo / "src" / "a-renamed.txt")
        self.write(
            "openspec/changes/demo/tasks.md",
            task_document(["- Rename: `src/a.txt` -> `src/a-renamed.txt`"]),
        )
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
            "--json",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        tree = data["candidate"].split(":", 1)[1]
        self.assertNotEqual(self.git("cat-file", "-e", f"{tree}:src/a.txt", check=False).returncode, 0)
        self.assertEqual(self.candidate_content(tree, "src/a-renamed.txt"), "a-reviewed\n")

    def test_verify_accepts_approved_commit_with_evidence_bookkeeping(self) -> None:
        snapshot = self.snapshot()
        self.write(
            "openspec/changes/demo/tasks.md",
            task_document(
                [
                    "- Modify: `src/a.txt`",
                    "- Delete: `src/b.txt`",
                    "- Create: `src/new file.txt`",
                ]
            )
            + f"\n- 复核候选：`{snapshot['candidate']}`\n",
        )
        self.write("openspec/changes/demo/acceptance.md", "验收草稿\n")
        commit = self.create_commit(
            [
                "src/a.txt",
                "src/b.txt",
                "src/new file.txt",
                "openspec/changes/demo",
            ],
            "feat: approved candidate",
        )
        self.assertEqual(self.git("rev-parse", "HEAD").stdout.strip(), commit)
        result = self.run_tool("verify", "--manifest", snapshot["manifest"], "--commit", "HEAD")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(snapshot["candidate"], result.stdout)
        staged = self.git("diff", "--cached", "--name-only").stdout.splitlines()
        self.assertIn("other/unrelated.txt", staged)
        self.assertNotIn("other/keep.txt", self.git("show", "--name-only", "--format=", "HEAD").stdout.splitlines())

    def test_verify_rejects_content_changed_after_review(self) -> None:
        snapshot = self.snapshot()
        self.write("src/a.txt", "tampered-after-review\n")
        self.write("openspec/changes/demo/tasks.md", task_document(["- Modify: `src/a.txt`"]) + "\n证据\n")
        self.create_commit(
            ["src/a.txt", "src/b.txt", "src/new file.txt", "openspec/changes/demo"],
            "bad: changed payload",
        )
        result = self.run_tool("verify", "--manifest", snapshot["manifest"], "--commit", "HEAD")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("src/a.txt", result.stderr)
        self.assertIn("不一致", result.stderr)

    def test_verify_rejects_missing_declared_file(self) -> None:
        snapshot = self.snapshot()
        self.write("openspec/changes/demo/tasks.md", task_document(["- Modify: `src/a.txt`"]) + "\n证据\n")
        self.create_commit(
            ["src/a.txt", "src/b.txt", "openspec/changes/demo"],
            "bad: omitted reviewed new file",
        )
        result = self.run_tool("verify", "--manifest", snapshot["manifest"], "--commit", "HEAD")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("漏交", result.stderr)
        self.assertIn("src/new file.txt", result.stderr)

    def test_verify_rejects_unrelated_path_in_commit(self) -> None:
        snapshot = self.snapshot()
        self.write("openspec/changes/demo/tasks.md", task_document(["- Modify: `src/a.txt`"]) + "\n证据\n")
        self.create_commit(
            [
                "src/a.txt",
                "src/b.txt",
                "src/new file.txt",
                "other/keep.txt",
                "openspec/changes/demo",
            ],
            "bad: unrelated payload",
        )
        result = self.run_tool("verify", "--manifest", snapshot["manifest"], "--commit", "HEAD")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("夹带", result.stderr)
        self.assertIn("other/keep.txt", result.stderr)


if __name__ == "__main__":
    unittest.main()
