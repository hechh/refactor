#!/usr/bin/env python3
"""Create and verify reviewable SDD candidates without committing first.

The upstream Superpowers review package is based on BASE..HEAD commits.  This
repository reviews an uncommitted task candidate before the controller commits
it.  This tool snapshots only the task's declared Files into a Git tree object,
so the candidate has a stable ``tree:<sha>`` identifier without changing the
real index, HEAD, or branch.  After the controller commits the approved files,
``verify`` checks that the committed payload still equals that tree.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from dataclasses import dataclass, field
from pathlib import Path
from typing import Dict, List, Optional, Sequence, Tuple


TREE_CANDIDATE_RE = re.compile(r"^tree:([0-9a-f]{40}|[0-9a-f]{64})$")
TASK_RE = re.compile(
    r"^### Task ([A-Za-z0-9.]+):[^\r\n]*\r?\n(.*?)(?=^### Task |\Z)",
    re.MULTILINE | re.DOTALL,
)
TASK_FILES_RE = re.compile(
    r"^[ \t]*\*\*Files:\*\*[ \t]*\r?\n(.*?)(?=^[ \t]*\*\*(?:规范条款：|Interfaces:)\*\*|\Z)",
    re.MULTILINE | re.DOTALL,
)
TASK_FILE_ENTRY_RE = re.compile(
    r"^[ \t]*[-*][ \t]+([\w-]+):[ \t]*(.*?)(?=^[ \t]*[-*][ \t]+|\Z)",
    re.MULTILINE | re.DOTALL,
)
CODESPAN_RE = re.compile(r"`([^`]+)`")
NO_TEST_FILE_RE = re.compile(
    r"^`?(?:无(?:自动化)?测试|无需测试|不适用|无|none|n/a|-)`?(?:$|[\s，,（(：:；;])",
    re.IGNORECASE,
)
WRITE_ACTIONS = {
    "create",
    "modify",
    "update",
    "test",
    "delete",
    "remove",
    "generate",
    "generated",
    "rename",
    "move",
}
FORBIDDEN_PATH_CHARS = set("\\\r\n\t\0*?[")


class CandidateError(RuntimeError):
    """A user-facing candidate creation or verification failure."""


@dataclass
class TaskDeclarations:
    actions_by_path: Dict[str, List[str]] = field(default_factory=dict)
    rename_groups: List[List[str]] = field(default_factory=list)

    @property
    def paths(self) -> List[str]:
        return list(self.actions_by_path)


def decode(data: bytes) -> str:
    return data.decode("utf-8", errors="replace")


def strip_comments(text: str) -> str:
    return re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)


def validate_task_path(raw: str) -> str:
    path = raw.strip()
    if not path or path.startswith("/") or re.match(r"^[A-Za-z]:", path):
        raise CandidateError(f"任务路径必须是仓库相对路径: {raw!r}")
    if any(char in FORBIDDEN_PATH_CHARS for char in path):
        raise CandidateError(f"任务路径包含不支持的字符: {raw!r}")
    parts = path.split("/")
    if any(part in {"", ".", ".."} for part in parts):
        raise CandidateError(f"任务路径必须是规范化文件路径且不能以 / 结尾: {raw!r}")
    return path


def parse_task_files(tasks_text: str, task_id: str) -> TaskDeclarations:
    matches = list(TASK_RE.finditer(tasks_text))
    selected = [match for match in matches if match.group(1) == task_id]
    if len(selected) != 1:
        available = ", ".join(match.group(1) for match in matches) or "无"
        raise CandidateError(f"未找到唯一的 Task {task_id}；可用任务: {available}")
    files_matches = TASK_FILES_RE.findall(selected[0].group(2))
    if not files_matches:
        raise CandidateError(f"Task {task_id} 缺少 **Files:** 块")

    declarations = TaskDeclarations()
    errors: List[str] = []
    for files in files_matches:
        for action, details in TASK_FILE_ENTRY_RE.findall(strip_comments(files)):
            action_key = action.casefold()
            if action_key not in WRITE_ACTIONS:
                continue
            details = details.strip()
            if action_key == "test" and NO_TEST_FILE_RE.match(details):
                continue
            found = CODESPAN_RE.findall(details)
            if not found:
                errors.append(f"Task {task_id} Files 的 {action} 条目缺少反引号路径: {details!r}")
                continue
            found_paths: List[str] = []
            for raw in found:
                try:
                    path = validate_task_path(raw)
                except CandidateError as exc:
                    errors.append(str(exc))
                    continue
                found_paths.append(path)
                declared_actions = declarations.actions_by_path.setdefault(path, [])
                if action_key not in declared_actions:
                    declared_actions.append(action_key)
            if action_key in {"rename", "move"}:
                if len(found_paths) != 2:
                    errors.append(
                        f"Task {task_id} Files 的 {action} 必须用两个反引号路径列出源和目标: {details!r}"
                    )
                else:
                    declarations.rename_groups.append(found_paths)
    if errors:
        raise CandidateError("\n".join(errors))
    if not declarations.paths:
        raise CandidateError(f"Task {task_id} 的 Files 没有可生成候选的写入或测试路径")
    return declarations


def validate_declared_state(
    repo: Path,
    base_entries: Dict[str, Dict[str, str]],
    declarations: TaskDeclarations,
) -> None:
    errors: List[str] = []
    for path, actions in declarations.actions_by_path.items():
        in_base = path in base_entries
        full_path = repo / Path(path)
        exists = os.path.lexists(full_path)
        is_file = full_path.is_file() or full_path.is_symlink()
        for action in actions:
            if action == "create":
                if not exists:
                    errors.append(f"Create 声明的文件在工作树不存在: {path}")
                elif not is_file:
                    errors.append(f"Create 声明的路径不是文件: {path}")
                elif in_base:
                    errors.append(f"Create 路径在基线已存在，应使用 Modify: {path}")
            elif action in {"modify", "update"}:
                if not exists:
                    errors.append(f"Modify 声明的文件在工作树缺失: {path}")
                elif not is_file:
                    errors.append(f"Modify 声明的路径不是文件: {path}")
                elif not in_base:
                    errors.append(f"Modify 路径不在基线中，新增文件应使用 Create: {path}")
            elif action in {"delete", "remove"}:
                if not in_base:
                    errors.append(f"Delete 路径不在基线中: {path}")
                if exists:
                    errors.append(f"Delete 声明的文件仍存在: {path}")
            elif action in {"rename", "move"}:
                continue
            else:
                if not exists:
                    errors.append(f"{action} 声明的文件在工作树不存在: {path}")
                elif not is_file:
                    errors.append(f"{action} 声明的路径不是文件: {path}")
    for source, target in declarations.rename_groups:
        source_full = repo / Path(source)
        target_full = repo / Path(target)
        if source not in base_entries:
            errors.append(f"Rename/Move 源路径不在基线中: {source}")
        if os.path.lexists(source_full):
            errors.append(f"Rename/Move 源路径在工作树仍存在: {source}")
        if not os.path.lexists(target_full) or not target_full.is_file():
            errors.append(f"Rename/Move 目标文件在工作树不存在: {target}")
    if errors:
        raise CandidateError("Files 声明与工作树状态不一致:\n" + "\n".join(errors))


def run_git(
    repo: Path,
    args: Sequence[str],
    *,
    env: Optional[Dict[str, str]] = None,
    check: bool = True,
) -> subprocess.CompletedProcess[bytes]:
    command = ["git", "-c", "core.quotePath=false", *args]
    result = subprocess.run(
        command,
        cwd=str(repo),
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=False,
    )
    if check and result.returncode != 0:
        rendered = " ".join(command)
        raise CandidateError(
            f"命令失败（退出码 {result.returncode}）: {rendered}\n{decode(result.stderr).strip()}"
        )
    return result


def git_text(repo: Path, args: Sequence[str], *, env: Optional[Dict[str, str]] = None) -> str:
    return decode(run_git(repo, args, env=env).stdout).strip()


def nul_paths(data: bytes) -> List[str]:
    return [decode(item) for item in data.split(b"\0") if item]


def discover_repo() -> Path:
    result = run_git(Path.cwd(), ["rev-parse", "--show-toplevel"])
    return Path(decode(result.stdout).strip()).resolve()


def resolve_change_dir(repo: Path, raw: str) -> Tuple[Path, str]:
    change_dir = Path(raw)
    if not change_dir.is_absolute():
        change_dir = Path.cwd() / change_dir
    change_dir = change_dir.resolve()
    if not change_dir.is_dir() or not (change_dir / "tasks.md").is_file():
        raise CandidateError(f"变更目录不存在或缺少 tasks.md: {change_dir}")
    try:
        relative = change_dir.relative_to(repo).as_posix()
    except ValueError as exc:
        raise CandidateError(f"变更目录必须位于仓库内: {change_dir}") from exc
    return change_dir, relative


def ensure_sdd_scratch_root(repo: Path) -> Path:
    base = repo / ".superpowers" / "sdd"
    base.mkdir(parents=True, exist_ok=True)
    ignore = base / ".gitignore"
    if not ignore.exists():
        ignore.write_text("*\n", encoding="utf-8")
    return base


def tree_entries(repo: Path, tree: str, paths: Sequence[str]) -> Dict[str, Dict[str, str]]:
    result = run_git(repo, ["ls-tree", "-r", "-z", "--full-tree", tree, "--", *paths])
    entries: Dict[str, Dict[str, str]] = {}
    for record in result.stdout.split(b"\0"):
        if not record:
            continue
        try:
            meta, raw_path = record.split(b"\t", 1)
            mode, obj_type, oid = decode(meta).split()
        except ValueError as exc:
            raise CandidateError(f"无法解析 git ls-tree 输出: {record!r}") from exc
        path = decode(raw_path)
        if path not in paths:
            raise CandidateError(f"git ls-tree 返回了任务范围外路径: {path}")
        entries[path] = {"mode": mode, "type": obj_type, "oid": oid}
    return entries


def make_review_bundle(
    repo: Path,
    base: str,
    candidate: str,
    task_id: str,
    change_rel: str,
    changed_paths: Sequence[str],
    paths: Sequence[str],
) -> str:
    tree = candidate.split(":", 1)[1] if candidate.startswith("tree:") else candidate
    diff = decode(
        run_git(
            repo,
            [
                "diff",
                "--no-ext-diff",
                "--no-color",
                "--find-renames",
                "--unified=10",
                base,
                tree,
                "--",
                *paths,
            ],
        ).stdout
    )
    stat = decode(
        run_git(repo, ["diff", "--no-ext-diff", "--no-color", "--stat", base, tree, "--", *paths]).stdout
    ).rstrip()
    lines = [
        "# SDD 未提交候选审查包",
        "",
        f"- 候选标识：`{candidate}`",
        f"- 基线提交：`{base}`",
        f"- 任务：`Task {task_id}`",
        f"- 变更记录目录：`{change_rel}`",
        "- 审查对象：只包含本任务 `Files` 声明路径的实际工作树内容；不含证据回填和未声明文件。",
        "",
        "## 变更路径",
        "",
        *[f"- `{path}`" for path in changed_paths],
        "",
        "## 统计",
        "",
        "```text",
        stat,
        "```",
        "",
        "## 完整差异",
        "",
        "```diff",
        diff.rstrip("\n"),
        "```",
        "",
    ]
    return "\n".join(lines)


def snapshot_command(args: argparse.Namespace) -> Dict[str, str]:
    repo = discover_repo()
    change_dir, change_rel = resolve_change_dir(repo, args.change_dir)
    tasks_text = (change_dir / "tasks.md").read_text(encoding="utf-8-sig")
    declarations = parse_task_files(tasks_text, args.task)
    paths = declarations.paths
    base = git_text(repo, ["rev-parse", "--verify", f"{args.base}^{{commit}}"])
    base_entries = tree_entries(repo, base, paths)
    validate_declared_state(repo, base_entries, declarations)

    with tempfile.TemporaryDirectory(prefix="sdd-candidate-") as temp_dir:
        temp_index = Path(temp_dir) / "index"
        env = os.environ.copy()
        env["GIT_INDEX_FILE"] = str(temp_index)
        run_git(repo, ["read-tree", base], env=env)
        run_git(repo, ["add", "-A", "-f", "--", *paths], env=env)
        tree = git_text(repo, ["write-tree"], env=env)

    changed_paths = nul_paths(
        run_git(repo, ["diff", "--name-only", "-z", "--no-renames", base, tree, "--", *paths]).stdout
    )
    if not changed_paths:
        raise CandidateError("任务候选相对基线没有变化；确认实现已写入任务 Files 声明的路径。")
    unexpected = sorted(set(changed_paths) - set(paths))
    if unexpected:
        raise CandidateError("候选包含任务 Files 外路径: " + ", ".join(unexpected))

    entries = tree_entries(repo, tree, paths)
    candidate = f"tree:{tree}"
    default_out = (
        ensure_sdd_scratch_root(repo)
        / change_dir.name
        / f"task-{args.task}"
        / f"candidate-{tree[:12]}"
    )
    out_dir = Path(args.out).resolve() if args.out else default_out
    out_dir.mkdir(parents=True, exist_ok=True)
    snapshot_dir = out_dir / "files"
    if snapshot_dir.exists():
        shutil.rmtree(snapshot_dir)
    snapshot_dir.mkdir()

    for path, metadata in entries.items():
        if metadata["type"] != "blob":
            raise CandidateError(f"任务候选暂只支持文件 blob，不支持 {metadata['type']}: {path}")
        target = snapshot_dir / Path(path)
        target.parent.mkdir(parents=True, exist_ok=True)
        blob = run_git(repo, ["cat-file", "blob", metadata["oid"]]).stdout
        target.write_bytes(blob)

    manifest = {
        "schema": 1,
        "change": change_dir.name,
        "change_path": change_rel,
        "task": args.task,
        "tasks_path": f"{change_rel}/tasks.md",
        "base": base,
        "candidate": candidate,
        "tree": tree,
        "declared_paths": paths,
        "changed_paths": changed_paths,
        "entries": entries,
    }
    manifest_path = out_dir / "manifest.json"
    manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    review_path = out_dir / "review.md"
    review_path.write_text(
        make_review_bundle(repo, base, candidate, args.task, change_rel, changed_paths, paths),
        encoding="utf-8",
    )
    return {
        "candidate": candidate,
        "base": base,
        "manifest": str(manifest_path),
        "review": str(review_path),
        "snapshot": str(snapshot_dir),
    }


def load_manifest(path: Path) -> Dict[str, object]:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise CandidateError(f"无法读取候选 manifest: {path}: {exc}") from exc
    if not isinstance(data, dict) or data.get("schema") != 1:
        raise CandidateError(f"不支持的候选 manifest 结构: {path}")
    for key in ("change_path", "task", "base", "candidate", "tree", "declared_paths"):
        if key not in data:
            raise CandidateError(f"候选 manifest 缺少字段 {key}: {path}")
    return data


def verify_command(args: argparse.Namespace) -> Dict[str, str]:
    repo = discover_repo()
    manifest_path = Path(args.manifest)
    if not manifest_path.is_absolute():
        manifest_path = (Path.cwd() / manifest_path).resolve()
    manifest = load_manifest(manifest_path)
    candidate = str(manifest["candidate"])
    match = TREE_CANDIDATE_RE.fullmatch(candidate)
    if not match or candidate != f"tree:{manifest['tree']}":
        raise CandidateError(f"manifest 的候选标识不合法: {candidate!r}")
    tree = str(manifest["tree"])
    base = str(manifest["base"])
    paths = [str(path) for path in manifest["declared_paths"]]  # type: ignore[union-attr]
    if not paths:
        raise CandidateError("manifest 没有声明路径")
    resolved_tree = git_text(repo, ["rev-parse", "--verify", f"{tree}^{{tree}}"])
    if resolved_tree != tree:
        raise CandidateError(f"候选 tree 不存在或类型不符: {candidate}")
    resolved_base = git_text(repo, ["rev-parse", "--verify", f"{base}^{{commit}}"])
    if resolved_base != base:
        raise CandidateError(f"基线不是完整提交标识: {base}")

    commit = git_text(repo, ["rev-parse", "--verify", f"{args.commit}^{{commit}}"])
    ancestry = run_git(repo, ["merge-base", "--is-ancestor", base, commit], check=False)
    if ancestry.returncode != 0:
        raise CandidateError(f"提交 {commit} 不是基线 {base} 的后代")
    parents = git_text(repo, ["rev-list", "--parents", "-n", "1", commit]).split()
    if len(parents) != 2 or parents[1] != base:
        raise CandidateError(
            f"提交 {commit} 必须是基线 {base} 的直接子提交；实际 parents: {' '.join(parents[1:]) or '无'}"
        )

    candidate_changes = set(
        nul_paths(
            run_git(repo, ["diff", "--name-only", "-z", "--no-renames", base, resolved_tree]).stdout
        )
    )
    if not candidate_changes:
        raise CandidateError("候选相对基线没有变化")
    extra_candidate = sorted(candidate_changes - set(paths))
    if extra_candidate:
        raise CandidateError("候选 tree 包含声明路径外内容: " + ", ".join(extra_candidate))

    actual_entries = tree_entries(repo, resolved_tree, paths)
    recorded_entries = manifest.get("entries")
    if recorded_entries != actual_entries:
        raise CandidateError("manifest.entries 与候选 tree 的实际内容不一致，manifest 可能被修改")
    committed_entries = tree_entries(repo, commit, paths)
    errors: List[str] = []
    for path in paths:
        expected = actual_entries.get(path)
        actual = committed_entries.get(path)
        if expected == actual:
            continue
        if expected is None:
            errors.append(f"提交重新包含已复核删除的文件: {path}")
        elif actual is None:
            errors.append(f"提交漏交已复核文件: {path}")
        else:
            errors.append(
                "提交内容与已复核候选不一致: "
                f"{path}（候选 {expected['mode']} {expected['oid']}，提交 {actual['mode']} {actual['oid']}）"
            )
    if errors:
        raise CandidateError("\n".join(errors))

    change_path = str(manifest["change_path"]).strip("/")
    allowed = set(paths)
    all_changes = nul_paths(
        run_git(repo, ["diff", "--name-only", "-z", "--no-renames", base, commit]).stdout
    )
    extra_commit = sorted(
        path
        for path in all_changes
        if path not in allowed and not path.startswith(change_path + "/")
    )
    if extra_commit:
        raise CandidateError("提交夹带了任务文件和本变更记录之外的路径: " + ", ".join(extra_commit))

    return {"commit": commit, "candidate": candidate, "verified_paths": str(len(paths))}


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="sdd_candidate.py",
        description="Create and verify immutable uncommitted SDD task candidates.",
    )
    subparsers = parser.add_subparsers(dest="command", required=True)

    snapshot = subparsers.add_parser("snapshot", help="Create a task-scoped uncommitted candidate tree.")
    snapshot.add_argument("--change-dir", required=True, help="OpenSpec change directory containing tasks.md")
    snapshot.add_argument("--task", required=True, help="Task id from '### Task <id>:'")
    snapshot.add_argument("--base", default="HEAD", help="Git revision before implementation (default: HEAD)")
    snapshot.add_argument("--out", help="Output directory (default: .superpowers/sdd/<change>/task-<id>/candidate-<sha>)")
    snapshot.add_argument("--json", action="store_true", help="Print machine-readable result")
    snapshot.set_defaults(func=snapshot_command)

    verify = subparsers.add_parser("verify", help="Verify a commit still contains the reviewed candidate payload.")
    verify.add_argument("--manifest", required=True, help="manifest.json written by snapshot")
    verify.add_argument("--commit", default="HEAD", help="Commit to verify (default: HEAD)")
    verify.add_argument("--json", action="store_true", help="Print machine-readable result")
    verify.set_defaults(func=verify_command)
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(list(argv) if argv is not None else None)
    try:
        result = args.func(args)
    except CandidateError as exc:
        print(f"错误：{exc}", file=sys.stderr)
        return 1
    if args.json:
        print(json.dumps(result, ensure_ascii=False))
    elif args.command == "snapshot":
        print(f"候选：{result['candidate']}")
        print(f"基线：{result['base']}")
        print(f"审查包：{result['review']}")
        print(f"候选文件快照：{result['snapshot']}")
        print(f"manifest：{result['manifest']}")
    else:
        print(
            f"✓ 提交 {result['commit']} 与已复核候选 {result['candidate']} 一致"
            f"（{result['verified_paths']} 个声明路径）"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
