from __future__ import annotations

import json
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from typing import Dict, Sequence
from unittest.mock import patch

import sdd_candidate


REPO_ROOT = Path(__file__).resolve().parents[2]
SCRIPT = REPO_ROOT / "openspec" / "scripts" / "sdd_candidate.py"
TREE_ID_RE = re.compile(r"^tree:(?:[0-9a-f]{40}|[0-9a-f]{64})$")


def task_document(files: Sequence[str]) -> str:
    file_lines = "\n".join(files)
    return f"""# fixture

<!-- plan-format: v3 -->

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


def handoff_task_document(files: Sequence[str]) -> str:
    file_lines = "\n".join(files)
    return f"""# fixture

<!-- plan-format: v3 -->

### Task 1.1: 派发与回填案例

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
  Run: `python -m unittest discover -s tests -p "test_*.py"`
  Expected: 全部通过
- [ ] **Step 3: 独立复核**
- [ ] **Step 4: 提交**
- **行为证据**：命令 `<cmd>`；退出码 `<0/nonzero>`；证据位置 `<文件:行>`。
- **规范证据**：
  - 实现者：`<实现者标识>`
  - 复核者：`<非实现者标识>`
  - 复核候选：`tree:<完整sha>`
  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
  | 项目规范 §4.2 | 待复核 | 待复核 |

## 验证
验证：见 acceptance.md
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
        self.write("openspec/changes/demo/.openspec.yaml", "x-change-type: governance\n")
        for template in ("implementer-prompt.md", "task-reviewer-prompt.md"):
            self.write(
                f".agents/skills/openspec-sdd-enterprise/{template}",
                (REPO_ROOT / ".agents" / "skills" / "openspec-sdd-enterprise" / template).read_text(
                    encoding="utf-8"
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

    def snapshot(self, *options: str) -> Dict[str, str]:
        result = self.run_tool(
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
            "--json",
            *options,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        self.assertRegex(data["candidate"], TREE_ID_RE)
        return data

    def record(self, manifest: str) -> subprocess.CompletedProcess[str]:
        return self.run_tool(
            "record",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--manifest",
            manifest,
            "--json",
        )

    def prepare_review(self, *options: str) -> subprocess.CompletedProcess[str]:
        return self.run_tool(
            "prepare-review", "--change-dir", "openspec/changes/demo", "--task", "1.1", "--json", *options,
        )

    def handoff_result(self, candidate: str, *, base: bool = True) -> Path:
        data = {
            "task": "1.1",
            "candidate": candidate,
            "implementer": "implementer-agent",
            "commands": [{"command": "check-task", "exit_code": 0, "evidence": ["src/a.txt:1"]}],
        }
        if base:
            data["base"] = self.base
        path = ".superpowers/sdd/demo/task-1.1/implementer-result.json"
        self.write(path, json.dumps(data))
        return self.repo / path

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

    def test_snapshot_id_only_matches_full_snapshot_without_writing_review_materials(self) -> None:
        identify = (
            "snapshot",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--base",
            self.base,
            "--id-only",
        )
        status_before = self.git("status", "--porcelain=v1").stdout
        dirty = self.run_tool(*identify)
        self.assertNotEqual(dirty.returncode, 0)
        self.assertIn("候选范围外", dirty.stderr)
        for path in ("other/unrelated.txt", "other/keep.txt", "other/outside.txt"):
            self.assertIn(path, dirty.stderr)
        self.assertEqual(self.git("status", "--porcelain=v1").stdout, status_before)
        self.assertFalse((self.repo / ".superpowers" / "sdd").exists())

        self.write("other/unrelated.txt", "unrelated-base\n")
        self.git("add", "--", "other/unrelated.txt")
        self.write("other/keep.txt", "keep-base\n")
        (self.repo / "other" / "outside.txt").unlink()
        self.write("openspec/changes/demo/notes.md", "允许的变更制品\n")
        status_before = self.git("status", "--porcelain=v1").stdout

        preview = self.snapshot("--id-only")
        self.assertEqual(self.git("status", "--porcelain=v1").stdout, status_before)
        self.assertFalse((self.repo / ".superpowers" / "sdd").exists())

        plain = self.run_tool(*identify)
        self.assertEqual(plain.returncode, 0, plain.stderr)
        self.assertEqual(plain.stdout.strip(), preview["candidate"])
        self.assertEqual(self.git("status", "--porcelain=v1").stdout, status_before)
        self.assertFalse((self.repo / ".superpowers" / "sdd").exists())

        full_snapshot = self.snapshot()
        self.assertEqual(preview["candidate"], full_snapshot["candidate"])
        self.assertTrue(Path(full_snapshot["manifest"]).is_file())
        self.assertTrue(Path(full_snapshot["review"]).is_file())
        self.assertTrue(Path(full_snapshot["snapshot"]).is_dir())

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

    def test_dispatch_implementer_uses_exact_task_block_without_trailing_sections(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        result = self.run_tool(
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "implementer",
            "--json",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        dispatch = Path(data["dispatch"]).read_text(encoding="utf-8")
        self.assertIn("### Task 1.1: 派发与回填案例", dispatch)
        self.assertIn('Run: `python -m unittest discover -s tests -p "test_*.py"`', dispatch)
        self.assertIn("Expected: 全部通过", dispatch)
        self.assertIn("**Step 3: 独立复核**", dispatch)
        self.assertIn("**Step 4: 提交**", dispatch)
        self.assertNotIn("## 验证", dispatch)
        self.assertNotIn("{{", dispatch)
        self.assertIn(str(self.repo), dispatch)
        self.assertIn("目标阶段：`治理`", dispatch)
        self.assertIn("implementer-result.json", dispatch)
        self.assertIn(f"--base {self.base} --id-only", dispatch)
        self.assertNotIn("implementer-report.md", dispatch)
        self.assertNotIn("report", data)
        result_data = json.loads(Path(data["result"]).read_text(encoding="utf-8"))
        self.assertEqual(result_data["task"], "1.1")
        self.assertEqual(data["base"], self.base)
        self.assertEqual(result_data["base"], self.base)
        self.assertEqual(result_data["candidate"], "")
        self.assertEqual(
            result_data["commands"][0]["command"],
            'python -m unittest discover -s tests -p "test_*.py"',
        )
        self.assertIsNone(result_data["commands"][0]["exit_code"])
        self.assertEqual(result_data["commands"][0]["evidence"], [])

    def test_snapshot_excludes_files_from_phase_and_verification_sections(self) -> None:
        tasks = task_document(["- Modify: `src/a.txt`"])
        tasks = tasks.replace(
            "**Files:**",
            "```markdown\n## Example heading\n### Task 9.9: example\n"
            "**Files:**\n- Modify: `other/keep.txt`\n```\n\n**Files:**",
            1,
        )
        for heading in ("## Phase 2", "## 验证"):
            with self.subTest(heading=heading):
                self.write(
                    "openspec/changes/demo/tasks.md",
                    tasks + f"\n{heading}\n\n**Files:**\n- Modify: `other/keep.txt`\n",
                )
                snapshot = self.snapshot()
                manifest = json.loads(Path(snapshot["manifest"]).read_text(encoding="utf-8"))
                self.assertEqual(manifest["declared_paths"], ["src/a.txt"])
                self.assertFalse((Path(snapshot["snapshot"]) / "other/keep.txt").exists())

    def test_dispatch_does_not_borrow_run_from_later_sections(self) -> None:
        tasks = task_document(["- Modify: `src/a.txt`"])
        tasks += (
            "\n```markdown\n### Task 9.9: example\n  Run: `echo example`\n```\n"
            "\n## Phase 2\n\n"
            "  Run: `echo phase`\n"
            "### Task 2.1: another task\n\n"
            "  Run: `echo another-task`\n"
            "\n## 验证\n\n"
            "  Run: `echo verification`\n"
        )
        self.write("openspec/changes/demo/tasks.md", tasks)
        result = self.run_tool(
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "implementer",
            "--json",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        dispatch = Path(data["dispatch"]).read_text(encoding="utf-8")
        self.assertIn("### Task 9.9: example", dispatch)
        for command in ("echo phase", "echo another-task", "echo verification"):
            self.assertNotIn(command, dispatch)
        result_data = json.loads(Path(data["result"]).read_text(encoding="utf-8"))
        self.assertEqual(result_data["commands"], [])

    def test_prepare_review_matches_manual_handoff_and_can_be_repeated(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        tasks = handoff_task_document(["- Modify: `src/a.txt`"])
        self.write(task_path, tasks)
        snapshot = self.snapshot()
        self.handoff_result(snapshot["candidate"])
        manual_record = self.record(snapshot["manifest"])
        self.assertEqual(manual_record.returncode, 0, manual_record.stderr)
        expected = (self.repo / task_path).read_bytes()
        manual_dispatch = self.run_tool(
            "dispatch", "--change-dir", "openspec/changes/demo", "--task", "1.1",
            "--role", "reviewer", "--manifest", snapshot["manifest"], "--json",
        )
        self.assertEqual(manual_dispatch.returncode, 0, manual_dispatch.stderr)
        expected_dispatch = Path(json.loads(manual_dispatch.stdout)["dispatch"]).read_bytes()
        self.write(task_path, tasks)
        status = self.git("status", "--short", "--", "src", "other").stdout

        prepared = self.prepare_review()
        self.assertEqual(prepared.returncode, 0, prepared.stderr)
        result = json.loads(prepared.stdout)
        self.assertEqual(result["candidate"], snapshot["candidate"])
        self.assertEqual(result["base"], self.base)
        self.assertEqual((self.repo / task_path).read_bytes(), expected)
        self.assertEqual(Path(result["dispatch"]).read_bytes(), expected_dispatch)
        self.assertEqual(self.git("status", "--short", "--", "src", "other").stdout, status)
        self.assertEqual(self.git("rev-parse", "HEAD").stdout.strip(), self.base)

        repeated = self.prepare_review()
        self.assertEqual(repeated.returncode, 0, repeated.stderr)
        self.assertEqual(json.loads(repeated.stdout), result)
        self.assertEqual((self.repo / task_path).read_bytes(), expected)
        self.assertEqual(Path(result["dispatch"]).read_bytes(), expected_dispatch)

    def test_prepare_review_keeps_task_record_on_stale_evidence_or_bad_reviewer_template(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        self.write(task_path, handoff_task_document(["- Modify: `src/a.txt`"]))
        old_snapshot = self.snapshot()
        self.handoff_result(old_snapshot["candidate"])
        self.write("src/a.txt", "changed after test\n")
        current = self.snapshot()
        self.assertNotEqual(current["candidate"], old_snapshot["candidate"])
        initial = (self.repo / task_path).read_bytes()

        stale_result = self.prepare_review()
        self.assertNotEqual(stale_result.returncode, 0)
        self.assertIn("candidate", stale_result.stderr)
        self.assertEqual((self.repo / task_path).read_bytes(), initial)
        self.assertFalse(Path(current["manifest"]).with_name("dispatch-reviewer.md").exists())

        self.handoff_result(current["candidate"])
        self.write(".agents/skills/openspec-sdd-enterprise/task-reviewer-prompt.md", "{{UNKNOWN_FIELD}}\n")
        bad_dispatch = self.prepare_review()
        self.assertNotEqual(bad_dispatch.returncode, 0)
        self.assertIn("UNKNOWN_FIELD", bad_dispatch.stderr)
        self.assertEqual((self.repo / task_path).read_bytes(), initial)
        self.assertFalse(Path(current["manifest"]).with_name("dispatch-reviewer.md").exists())

    def test_prepare_review_rejects_base_drift_and_uses_explicit_base_for_legacy_result(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        self.write(task_path, handoff_task_document(["- Modify: `src/a.txt`"]))
        snapshot = self.snapshot()
        self.handoff_result(snapshot["candidate"], base=False)
        initial = (self.repo / task_path).read_bytes()
        without_base = self.prepare_review()
        self.assertNotEqual(without_base.returncode, 0)
        self.assertIn("--base", without_base.stderr)
        self.assertEqual((self.repo / task_path).read_bytes(), initial)
        legacy = self.prepare_review("--base", self.base)
        self.assertEqual(legacy.returncode, 0, legacy.stderr)

        self.handoff_result(snapshot["candidate"])
        recorded = (self.repo / task_path).read_bytes()
        self.git("commit", "--allow-empty", "--only", "-q", "-m", "advance baseline")
        moved = self.prepare_review()
        self.assertNotEqual(moved.returncode, 0)
        self.assertIn("HEAD", moved.stderr)
        self.assertEqual((self.repo / task_path).read_bytes(), recorded)

    def test_prepare_review_rejects_plan_changed_during_snapshot(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        tasks = handoff_task_document(["- Modify: `src/a.txt`"])
        changed_tasks = tasks.replace("src/a.txt", "other/keep.txt")
        self.write(task_path, tasks)
        snapshot = self.snapshot()
        self.handoff_result(snapshot["candidate"])
        args = sdd_candidate.build_parser().parse_args([
            "prepare-review", "--change-dir", str(self.repo / "openspec/changes/demo"), "--task", "1.1",
        ])
        make_snapshot = sdd_candidate.snapshot_command

        def edit_plan_after_snapshot(snapshot_args, *, tasks_text=None):
            result = make_snapshot(snapshot_args, tasks_text=tasks_text)
            self.write(task_path, changed_tasks)
            return result

        with patch.object(sdd_candidate, "discover_repo", return_value=self.repo):
            with patch.object(sdd_candidate, "snapshot_command", side_effect=edit_plan_after_snapshot):
                with self.assertRaisesRegex(sdd_candidate.CandidateError, r"tasks\.md.*发生变化"):
                    sdd_candidate.prepare_review_command(args)
        self.assertEqual((self.repo / task_path).read_text(encoding="utf-8"), changed_tasks)
        self.assertFalse(Path(snapshot["manifest"]).with_name("dispatch-reviewer.md").exists())

    def test_prepare_review_rejects_previous_review_for_a_different_candidate(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        tasks = handoff_task_document(["- Modify: `src/a.txt`"])
        self.write(task_path, tasks)
        previous = self.snapshot()
        tasks = tasks.replace("tree:<完整sha>", previous["candidate"])
        tasks = tasks.replace("<非实现者标识>", "reviewer-agent")
        tasks = tasks.replace("- [ ] **Step 3:", "- [x] **Step 3:")
        self.write(task_path, tasks)
        original = (self.repo / task_path).read_bytes()
        self.write("src/a.txt", "changed after review\n")
        current = self.snapshot()
        self.handoff_result(current["candidate"])

        result = self.prepare_review()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("撤回", result.stderr)
        self.assertEqual((self.repo / task_path).read_bytes(), original)
        self.assertFalse(Path(current["manifest"]).with_name("dispatch-reviewer.md").exists())

    def test_dispatch_reviewer_requires_manifest_and_renders_candidate_paths(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        snapshot = self.snapshot()
        missing = self.run_tool(
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "reviewer",
        )
        self.assertNotEqual(missing.returncode, 0)
        self.assertIn("--manifest", missing.stderr)

        result = self.run_tool(
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "reviewer",
            "--manifest",
            snapshot["manifest"],
            "--json",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        dispatch = Path(data["dispatch"]).read_text(encoding="utf-8")
        self.assertIn(snapshot["candidate"], dispatch)
        self.assertIn(snapshot["manifest"], dispatch)
        self.assertIn(snapshot["review"], dispatch)
        self.assertIn(snapshot["snapshot"], dispatch)
        self.assertIn("### Task 1.1: 派发与回填案例", dispatch)
        self.assertIn("不得改写候选 ID、实现者、命令结果或证据位置", dispatch)
        self.assertNotIn("{{", dispatch)

    def test_dispatch_reviewer_rejects_manifest_for_candidate_already_replaced(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        old_snapshot = self.snapshot()
        self.write("src/a.txt", "a-repaired\n")
        snapshot = self.snapshot()
        self.assertNotEqual(snapshot["candidate"], old_snapshot["candidate"])
        self.write(
            ".superpowers/sdd/demo/task-1.1/implementer-result.json",
            json.dumps(
                {
                    "task": "1.1",
                    "candidate": snapshot["candidate"],
                    "implementer": "implementer-agent",
                    "commands": [{"command": "check-a", "exit_code": 0, "evidence": ["a.py:1"]}],
                }
            ),
        )
        recorded = self.record(snapshot["manifest"])
        self.assertEqual(recorded.returncode, 0, recorded.stderr)
        tasks_path = self.repo / "openspec/changes/demo/tasks.md"
        before = tasks_path.read_bytes()
        dispatch_args = (
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "reviewer",
            "--json",
            "--manifest",
        )

        rejected = self.run_tool(*dispatch_args, old_snapshot["manifest"])
        self.assertNotEqual(rejected.returncode, 0)
        self.assertIn(old_snapshot["candidate"], rejected.stderr)
        self.assertIn(snapshot["candidate"], rejected.stderr)
        self.assertFalse(Path(old_snapshot["manifest"]).with_name("dispatch-reviewer.md").exists())
        self.assertEqual(tasks_path.read_bytes(), before)

        accepted = self.run_tool(*dispatch_args, snapshot["manifest"])
        self.assertEqual(accepted.returncode, 0, accepted.stderr)
        dispatch_path = Path(json.loads(accepted.stdout)["dispatch"])
        dispatch = dispatch_path.read_text(encoding="utf-8")
        self.assertIn(snapshot["candidate"], dispatch)
        self.assertNotIn(old_snapshot["candidate"], dispatch)

    def test_record_fills_candidate_results_and_evidence_but_keeps_review_judgment(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        snapshot = self.snapshot()
        report = {
            "task": "1.1",
            "candidate": snapshot["candidate"],
            "implementer": "implementer-agent",
            "commands": [
                {
                    "command": 'python -m unittest discover -s tests -p "test_*.py"',
                    "exit_code": 0,
                    "evidence": ["tests/test_case.py:12"],
                }
            ],
        }
        result_file = self.repo / ".superpowers" / "sdd" / "demo" / "task-1.1" / "implementer-result.json"
        result_file.parent.mkdir(parents=True, exist_ok=True)
        result_file.write_text(json.dumps(report, ensure_ascii=False), encoding="utf-8")
        before = (self.repo / "openspec/changes/demo/tasks.md").read_text(encoding="utf-8")

        result = self.record(snapshot["manifest"])
        self.assertEqual(result.returncode, 0, result.stderr)
        data = json.loads(result.stdout)
        self.assertEqual(data["candidate"], snapshot["candidate"])
        tasks_after = (self.repo / "openspec/changes/demo/tasks.md").read_text(encoding="utf-8")
        self.assertIn(f"- 复核候选：`{snapshot['candidate']}`", tasks_after)
        self.assertIn("- 实现者：`implementer-agent`", tasks_after)
        self.assertIn(
            '- **行为证据**：命令 `python -m unittest discover -s tests -p "test_*.py"`；退出码 0；证据位置 `tests/test_case.py:12`。',
            tasks_after,
        )
        self.assertIn("- 复核者：`<非实现者标识>`", tasks_after)
        self.assertIn("| 项目规范 §4.2 | 待复核 | 待复核 |", tasks_after)
        self.assertNotIn("exit_code", tasks_after)
        self.assertNotEqual(before, tasks_after)

        self.write(
            "openspec/changes/demo/tasks.md",
            tasks_after.replace("`<非实现者标识>`", "`reviewer-agent`")
            .replace("| 待复核 | 待复核 |", "| 通过 | `src/a.txt:1` |")
            .replace("- [ ] **Step 3", "- [x] **Step 3"),
        )
        tasks_path = self.repo / "openspec/changes/demo/tasks.md"
        reviewed = tasks_path.read_bytes()
        second = self.record(snapshot["manifest"])
        self.assertEqual(second.returncode, 0, second.stderr)
        self.assertEqual(tasks_path.read_bytes(), reviewed)

    def test_record_rejects_missing_or_stale_result_candidate_without_modifying_tasks(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        old_snapshot = self.snapshot()
        self.write("src/a.txt", "a-repaired\n")
        snapshot = self.snapshot()
        self.assertNotEqual(snapshot["candidate"], old_snapshot["candidate"])
        tasks_path = self.repo / "openspec/changes/demo/tasks.md"
        before = tasks_path.read_bytes()
        report = {
            "task": "1.1",
            "implementer": "implementer-agent",
            "commands": [{"command": "check-a", "exit_code": 0, "evidence": ["a.py:1"]}],
        }
        report_path = ".superpowers/sdd/demo/task-1.1/implementer-result.json"
        for candidate_fields in ({}, {"candidate": ""}, {"candidate": old_snapshot["candidate"]}):
            with self.subTest(candidate_fields=candidate_fields):
                self.write(report_path, json.dumps({**report, **candidate_fields}))
                result = self.record(snapshot["manifest"])
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("candidate", result.stderr)
                self.assertEqual(tasks_path.read_bytes(), before)

    def test_record_requires_withdrawing_old_review_when_candidate_changes(self) -> None:
        task_path = "openspec/changes/demo/tasks.md"
        task_document = handoff_task_document(["- Modify: `src/a.txt`"])
        self.write(task_path, task_document)
        old_snapshot = self.snapshot()
        self.write("src/a.txt", "a-repaired\n")
        snapshot = self.snapshot()
        self.assertNotEqual(snapshot["candidate"], old_snapshot["candidate"])
        self.write(
            ".superpowers/sdd/demo/task-1.1/implementer-result.json",
            json.dumps(
                {
                    "task": "1.1",
                    "candidate": snapshot["candidate"],
                    "implementer": "implementer-agent",
                    "commands": [{"command": "check-a", "exit_code": 0, "evidence": ["a.py:1"]}],
                }
            ),
        )
        pending = task_document.replace("tree:<完整sha>", old_snapshot["candidate"]).replace(
            "- [ ] **Step 2", "- [x] **Step 2"
        )
        tasks_path = self.repo / task_path
        for old, new in (
            ("`<非实现者标识>`", "`reviewer-agent`"),
            ("| 待复核 | 待复核 |", "| 未验证 | 待复核 |"),
            ("| 待复核 | 待复核 |", "| 待复核 | `src/a.txt:1` |"),
            ("- [ ] **Step 3", "- [x] **Step 3"),
            ("- [ ] **Step 4", "- [x] **Step 4"),
        ):
            with self.subTest(old_review=new):
                self.write(task_path, pending.replace(old, new))
                before = tasks_path.read_bytes()
                result = self.record(snapshot["manifest"])
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("撤回", result.stderr)
                self.assertEqual(tasks_path.read_bytes(), before)

        self.write(task_path, pending)
        result = self.record(snapshot["manifest"])
        self.assertEqual(result.returncode, 0, result.stderr)
        recorded = tasks_path.read_text(encoding="utf-8")
        self.assertIn(f"- 复核候选：`{snapshot['candidate']}`", recorded)
        self.assertIn("- [x] **Step 2", recorded)
        self.assertIn("- [ ] **Step 3", recorded)
        self.assertIn("- [ ] **Step 4", recorded)
        self.assertIn("- 复核者：`<非实现者标识>`", recorded)
        self.assertIn("| 项目规范 §4.2 | 待复核 | 待复核 |", recorded)

    def test_record_rejects_incomplete_result_without_modifying_tasks(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        snapshot = self.snapshot()
        before = (self.repo / "openspec/changes/demo/tasks.md").read_bytes()
        report_file = self.repo / ".superpowers" / "sdd" / "demo" / "task-1.1" / "implementer-result.json"
        report_file.parent.mkdir(parents=True, exist_ok=True)
        for bad in (
            {"task": "wrong", "implementer": "i", "commands": [{"command": "x", "exit_code": 0, "evidence": ["a"]}]},
            {"task": "1.1", "implementer": "", "commands": [{"command": "x", "exit_code": 0, "evidence": ["a"]}]},
            {"task": "1.1", "implementer": "i", "commands": [{"command": "x", "exit_code": None, "evidence": ["a"]}]},
            {"task": "1.1", "implementer": "i", "commands": [{"command": "x", "exit_code": 0, "evidence": []}]},
            {"task": "1.1", "implementer": "i", "commands": []},
        ):
            report_file.write_text(json.dumps({**bad, "candidate": snapshot["candidate"]}), encoding="utf-8")
            result = self.run_tool(
                "record",
                "--change-dir",
                "openspec/changes/demo",
                "--task",
                "1.1",
                "--manifest",
                snapshot["manifest"],
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(before, (self.repo / "openspec/changes/demo/tasks.md").read_bytes())

    def test_record_rejects_placeholder_implementer_without_modifying_tasks(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        snapshot = self.snapshot()
        before = (self.repo / "openspec/changes/demo/tasks.md").read_bytes()
        report_file = self.repo / ".superpowers" / "sdd" / "demo" / "task-1.1" / "implementer-result.json"
        report_file.parent.mkdir(parents=True, exist_ok=True)
        report_file.write_text(
            json.dumps(
                {
                    "task": "1.1",
                    "candidate": snapshot["candidate"],
                    "implementer": "<实现者标识>",
                    "commands": [{"command": "x", "exit_code": 0, "evidence": ["a"]}],
                }
            ),
            encoding="utf-8",
        )
        result = self.run_tool(
            "record",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--manifest",
            snapshot["manifest"],
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("implementer", result.stderr)
        self.assertEqual(before, (self.repo / "openspec/changes/demo/tasks.md").read_bytes())

    def test_dispatch_and_record_reject_tampered_manifest_candidate(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        snapshot = self.snapshot()
        original_path = Path(snapshot["manifest"])
        original = json.loads(original_path.read_text(encoding="utf-8"))
        before = (self.repo / "openspec/changes/demo/tasks.md").read_bytes()
        bad_path = original_path.with_name("tampered-manifest.json")
        for mutation, message in (
            ({"tree": "0" * 40, "candidate": "tree:" + "0" * 40}, "候选 tree"),
            ({"entries": {}}, "entries"),
        ):
            manifest = json.loads(json.dumps(original))
            manifest.update(mutation)
            bad_path.write_text(json.dumps(manifest), encoding="utf-8")
            for extra in (
                ["dispatch", "--role", "reviewer"],
                ["record"],
            ):
                result = self.run_tool(
                    extra[0],
                    "--change-dir",
                    "openspec/changes/demo",
                    "--task",
                    "1.1",
                    "--manifest",
                    str(bad_path),
                    *extra[1:],
                )
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)
                self.assertEqual(before, (self.repo / "openspec/changes/demo/tasks.md").read_bytes())

    def test_record_preserves_bom_crlf_and_multiple_commands(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        tasks_path = self.repo / "openspec/changes/demo/tasks.md"
        tasks_text = tasks_path.read_text(encoding="utf-8").replace(
            "- **规范证据**：",
            "- 证据备注：保留本行\n"
            "- **行为证据**：命令 `obsolete-check`；退出码 0；证据位置 `obsolete.log`。\n"
            "- **规范证据**：",
        )
        tasks_path.write_bytes(
            b"\xef\xbb\xbf" + tasks_text.replace("\n", "\r\n").encode("utf-8")
        )
        snapshot = self.snapshot()
        report_file = self.repo / ".superpowers" / "sdd" / "demo" / "task-1.1" / "implementer-result.json"
        report_file.parent.mkdir(parents=True, exist_ok=True)
        report_file.write_text(
            json.dumps(
                {
                    "task": "1.1",
                    "candidate": snapshot["candidate"],
                    "implementer": "implementer-agent",
                    "commands": [
                        {"command": "check-a", "exit_code": 0, "evidence": ["a.py:1"]},
                        {"command": "check-b", "exit_code": 2, "evidence": ["b.py:2", "out.txt:3"]},
                    ],
                }
            ),
            encoding="utf-8",
        )
        result = self.run_tool(
            "record",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--manifest",
            snapshot["manifest"],
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        raw = tasks_path.read_bytes()
        self.assertTrue(raw.startswith(b"\xef\xbb\xbf"))
        self.assertIn(b"\r\n", raw)
        self.assertNotIn(b"\n", raw.replace(b"\r\n", b""))
        tasks_after = raw.decode("utf-8-sig")
        self.assertEqual(tasks_after.count("**行为证据**"), 2)
        self.assertNotIn("obsolete-check", tasks_after)
        self.assertIn("- 证据备注：保留本行", tasks_after)
        self.assertIn("退出码 2；证据位置 `b.py:2`、`out.txt:3`", tasks_after)
        self.assertIn(f"- 复核候选：`{snapshot['candidate']}`", tasks_after)
        self.assertIn("| 项目规范 §4.2 | 待复核 | 待复核 |", tasks_after)

    def test_dispatch_rejects_duplicate_change_type_metadata(self) -> None:
        self.write(
            "openspec/changes/demo/tasks.md",
            handoff_task_document(["- Modify: `src/a.txt`"]),
        )
        self.write(
            "openspec/changes/demo/.openspec.yaml",
            "x-change-type: governance\nx-change-type: code\n",
        )
        result = self.run_tool(
            "dispatch",
            "--change-dir",
            "openspec/changes/demo",
            "--task",
            "1.1",
            "--role",
            "implementer",
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("x-change-type", result.stderr)


if __name__ == "__main__":
    unittest.main()
