#!/usr/bin/env python3
"""Create, hand off, record, and verify reviewable SDD candidates without committing first.

The upstream Superpowers review package is based on BASE..HEAD commits.  This
repository reviews an uncommitted task candidate before the controller commits
it.  This tool snapshots only the task's declared Files into a Git tree object,
so the candidate has a stable ``tree:<sha>`` identifier without changing the
real index, HEAD, or branch.  After the controller commits the approved files,
``verify`` checks that the committed payload still equals that tree.

``dispatch`` renders the role prompt from the exact Task block, and ``record``
applies the manifest candidate plus the implementer's command/result record to
that Task block without touching the independent reviewer's verdict columns.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Dict, List, Optional, Sequence, Tuple

# Keep checks from creating untracked files in the task worktree.
sys.dont_write_bytecode = True
from workflow_task import (
    RUN_COMMAND_RE,
    TaskBlock,
    TaskDeclarations,
    TaskFilesError,
    iter_task_blocks,
    mask_fenced_code,
    parse_files,
)


TREE_CANDIDATE_RE = re.compile(r"^tree:([0-9a-f]{40}|[0-9a-f]{64})$")
PLACEHOLDER_RE = re.compile(r"\{\{([A-Z_]+)\}\}")


class CandidateError(RuntimeError):
    """A user-facing candidate creation or verification failure."""


def decode(data: bytes) -> str:
    return data.decode("utf-8", errors="replace")


def strip_comments(text: str) -> str:
    return re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)


def parse_task_files(tasks_text: str, task_id: str) -> TaskDeclarations:
    task = find_task_block(tasks_text, task_id)
    try:
        declarations = parse_files(task)
    except TaskFilesError as exc:
        raise CandidateError(str(exc)) from exc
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


def task_scratch_dir(repo: Path, change_dir: Path, task_id: str) -> Path:
    return ensure_sdd_scratch_root(repo) / change_dir.name / f"task-{task_id}"


def read_change_type(change_dir: Path) -> str:
    metadata_path = change_dir / ".openspec.yaml"
    if not metadata_path.is_file():
        return ""
    assignments = 0
    found: List[str] = []
    for raw_line in metadata_path.read_text(encoding="utf-8-sig").splitlines():
        if not raw_line or raw_line != raw_line.lstrip() or raw_line.startswith("#"):
            continue
        key, separator, raw_value = raw_line.partition(":")
        if separator and key.strip() == "x-change-type":
            assignments += 1
            value = raw_value.split("#", 1)[0].strip().strip("'\"")
            if value:
                found.append(value)
    if assignments == 1 and len(found) == 1 and found[0] in {"code", "governance", "docs"}:
        return found[0]
    return ""


def dispatch_stage(change_dir: Path) -> str:
    change_type = read_change_type(change_dir)
    if change_type == "code":
        return "IMPLEMENTATION"
    if change_type in {"governance", "docs"}:
        return "治理"
    raise CandidateError(
        "无法确定目标阶段：变更目录缺少有效的 .openspec.yaml x-change-type: code|governance|docs。"
    )


def find_task_block(tasks_text: str, task_id: str) -> TaskBlock:
    matches = list(iter_task_blocks(tasks_text))
    selected = [match for match in matches if match.task_id == task_id]
    if len(selected) != 1:
        available = ", ".join(match.task_id for match in matches) or "无"
        raise CandidateError(f"未找到唯一的 Task {task_id}；可用任务: {available}")
    return selected[0]


def extract_run_expectations(task_block: str) -> str:
    lines = [
        line.strip()
        for line in strip_comments(task_block).splitlines()
        if re.match(r"^(?:Run|Expected):", line.strip())
    ]
    if not lines:
        return "- 任务块未单列 Run / Expected；按完整任务块执行。"
    return "\n".join(f"- {line}" for line in lines)


def extract_run_commands(task_block: str) -> List[str]:
    commands = (run.strip() for run in RUN_COMMAND_RE.findall(strip_comments(task_block)))
    return [command for command in commands if command and not re.search(r"[<>]", command)]


def markdown_code(text: str) -> str:
    if "`" in text:
        return f"`` {text} ``"
    return f"`{text}`"


def fill_placeholders(template: str, values: Dict[str, str]) -> str:
    def replace(match: re.Match[str]) -> str:
        name = match.group(1)
        if name not in values:
            raise CandidateError(f"派发模板包含未知占位符: {{{{{name}}}}}")
        return values[name]

    rendered = PLACEHOLDER_RE.sub(replace, template)
    leftover = sorted(set(PLACEHOLDER_RE.findall(rendered)))
    if leftover:
        raise CandidateError("派发模板仍有未替换占位符: " + ", ".join(leftover))
    return rendered


def read_implementer_result(path: Path, task_id: str) -> Dict[str, object]:
    try:
        data = json.loads(path.read_text(encoding="utf-8-sig"))
    except (OSError, json.JSONDecodeError) as exc:
        raise CandidateError(f"无法读取实现结果记录: {path}: {exc}") from exc
    if not isinstance(data, dict):
        raise CandidateError("实现结果记录必须是 JSON 对象。")
    if str(data.get("task")) != task_id:
        raise CandidateError(f"实现结果记录属于 Task {data.get('task')}，不是 Task {task_id}。")
    return data


def resolve_result_base(
    repo: Path, revision: Optional[str], report: Dict[str, object], *, use_head: bool
) -> str:
    pinned = report.get("base")
    if pinned is not None:
        if not isinstance(pinned, str) or not re.fullmatch(r"[0-9a-f]{40}|[0-9a-f]{64}", pinned):
            raise CandidateError("实现结果记录的 base 必须是固定基线的完整提交 ID。")
        if git_text(repo, ["rev-parse", "--verify", f"{pinned}^{{commit}}"]) != pinned:
            raise CandidateError("实现结果记录的 base 必须直接指向提交。")
        if revision and git_text(repo, ["rev-parse", "--verify", f"{revision}^{{commit}}"]) != pinned:
            raise CandidateError(f"--base 与实现结果记录的固定基线 {pinned} 不一致。")
        return pinned
    if not revision and not use_head:
        raise CandidateError("实现结果记录缺少固定基线。请为旧记录显式指定执行验证时的 --base。")
    return git_text(repo, ["rev-parse", "--verify", f"{revision or 'HEAD'}^{{commit}}"])


def write_result_template(path: Path, task_id: str, base: str, commands: Sequence[str]) -> None:
    payload = {
        "task": task_id,
        "base": base,
        "candidate": "",
        "implementer": "",
        "commands": [
            {"command": command, "exit_code": None, "evidence": []}
            for command in commands
        ],
    }
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(payload, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def resolve_manifest_path(raw: str) -> Path:
    path = Path(raw)
    if not path.is_absolute():
        path = Path.cwd() / path
    path = path.resolve()
    if not path.is_file():
        raise CandidateError(f"manifest 不存在: {path}")
    return path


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


def check_test_worktree(repo: Path, env: Dict[str, str], change_path: str) -> None:
    modified = nul_paths(run_git(repo, ["diff", "--name-only", "-z"], env=env).stdout)
    untracked = nul_paths(
        run_git(repo, ["ls-files", "-z", "--others", "--exclude-standard"], env=env).stdout
    )
    bookkeeping = (change_path + "/", ".superpowers/sdd/")
    outside = sorted({path for path in modified + untracked if not path.startswith(bookkeeping)})
    if outside:
        raise CandidateError(
            "受测工作树包含候选范围外的改动: " + ", ".join(outside)
            + "。请在与候选基线和任务文件一致的工作树运行定向验证。"
        )


def snapshot_command(args: argparse.Namespace, *, tasks_text: Optional[str] = None) -> Dict[str, str]:
    repo = discover_repo()
    change_dir, change_rel = resolve_change_dir(repo, args.change_dir)
    if tasks_text is None:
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
        if args.id_only:
            check_test_worktree(repo, env, change_rel)

    changed_paths = nul_paths(
        run_git(repo, ["diff", "--name-only", "-z", "--no-renames", base, tree, "--", *paths]).stdout
    )
    if not changed_paths:
        raise CandidateError("任务候选相对基线没有变化；确认实现已写入任务 Files 声明的路径。")
    unexpected = sorted(set(changed_paths) - set(paths))
    if unexpected:
        raise CandidateError("候选包含任务 Files 外路径: " + ", ".join(unexpected))

    candidate = f"tree:{tree}"
    if args.id_only:
        return {"candidate": candidate, "base": base}

    entries = tree_entries(repo, tree, paths)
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


def validate_manifest_candidate(repo: Path, manifest: Dict[str, object]) -> str:
    tree = str(manifest.get("tree", ""))
    candidate = str(manifest.get("candidate", ""))
    if not TREE_CANDIDATE_RE.fullmatch(candidate) or candidate != f"tree:{tree}":
        raise CandidateError("manifest 的候选标识不合法。")
    try:
        resolved = git_text(repo, ["rev-parse", "--verify", f"{tree}^{{tree}}"])
    except CandidateError as exc:
        raise CandidateError(f"manifest 的候选 tree 不存在或无法解析: {candidate}") from exc
    if resolved != tree:
        raise CandidateError(f"manifest 的候选 tree 不存在或类型不符: {candidate}")
    paths = manifest.get("declared_paths")
    if not isinstance(paths, list) or not paths or not all(isinstance(path, str) for path in paths):
        raise CandidateError("manifest 的 declared_paths 必须是非空路径列表。")
    actual_entries = tree_entries(repo, tree, paths)
    if manifest.get("entries") != actual_entries:
        raise CandidateError("manifest.entries 与候选 tree 的实际内容不一致，manifest 可能被修改")
    return candidate


def dispatch_command(args: argparse.Namespace, *, tasks_text: Optional[str] = None) -> Dict[str, object]:
    repo = discover_repo()
    change_dir, change_rel = resolve_change_dir(repo, args.change_dir)
    if tasks_text is None:
        tasks_text = (change_dir / "tasks.md").read_text(encoding="utf-8-sig")
    match = find_task_block(tasks_text, args.task)
    task_block = match.text.rstrip("\n")
    stage = dispatch_stage(change_dir)
    values: Dict[str, str] = {
        "WORKDIR": str(repo),
        "STAGE": stage,
        "CHANGE_DIR": str(change_dir),
        "TASK_ID": args.task,
        "TASK_BLOCK": task_block,
    }
    result: Dict[str, object] = {"role": args.role, "task": args.task}
    pending_result = None

    if args.role == "implementer":
        if args.manifest:
            raise CandidateError("implementer 派发不使用 --manifest；审查者派发才需要 snapshot 生成的 manifest。")
        template_path = repo / ".agents" / "skills" / "openspec-sdd-enterprise" / "implementer-prompt.md"
        task_dir = task_scratch_dir(repo, change_dir, args.task)
        result_path = task_dir / "implementer-result.json"
        existing = read_implementer_result(result_path, args.task) if result_path.exists() else None
        base = resolve_result_base(repo, args.base, existing or {}, use_head=True)
        if existing is None:
            pending_result = result_path
        default_out = task_dir / "dispatch-implementer.md"
        identify = (
            'python -X utf8 openspec/scripts/sdd_candidate.py snapshot '
            f'--change-dir "{change_dir}" --task {args.task} --base {base} --id-only'
        )
        values.update(
            {
                "RUN_AND_EXPECTED": (
                    f"{extract_run_expectations(match.body)}\n\n"
                    f"在定向验证前后，用同一任务基线运行 {markdown_code(identify)} 计算受测候选 ID。"
                    "如发现候选范围外改动，在隔离的工作树验证。"
                    "使用已生成的 `implementer-result.json` 骨架，保留固定的 `base` 和 `candidate` 字段；"
                    "两次 ID 一致时填入实际受测的 ID。若代码或测试输入变化，重新验证受影响项。"
                    "不要把主执行者事后生成的 ID 填进旧结果。"
                ),
                "RESULT_PATH": str(result_path),
            }
        )
        result.update({"result": str(result_path), "base": base, "template_created": existing is None})
    else:
        if args.base:
            raise CandidateError("reviewer 派发的基线由 --manifest 决定。")
        if not args.manifest:
            raise CandidateError("reviewer 派发需要 --manifest（由 snapshot 返回）。")
        manifest_path = resolve_manifest_path(args.manifest)
        manifest = load_manifest(manifest_path)
        if str(manifest.get("task")) != args.task:
            raise CandidateError(
                f"manifest 属于 Task {manifest.get('task')}，不是请求的 Task {args.task}。"
            )
        if str(manifest.get("change_path", "")).strip("/") != change_rel.strip("/"):
            raise CandidateError(
                f"manifest 的变更目录 {manifest.get('change_path')!r} 与 --change-dir 不一致。"
            )
        candidate = validate_manifest_candidate(repo, manifest)
        recorded = recorded_task_candidate(task_block, args.task)
        if TREE_CANDIDATE_RE.fullmatch(recorded) and recorded != candidate:
            raise CandidateError(
                f"Task {args.task} 当前记录的候选是 {recorded}，不能派发 {candidate} 的审查。"
            )
        candidate_dir = manifest_path.parent
        review_path = candidate_dir / "review.md"
        snapshot_dir = candidate_dir / "files"
        if not review_path.is_file():
            raise CandidateError(f"审查包不存在: {review_path}")
        if not snapshot_dir.is_dir():
            raise CandidateError(f"候选文件快照目录不存在: {snapshot_dir}")
        template_path = repo / ".agents" / "skills" / "openspec-sdd-enterprise" / "task-reviewer-prompt.md"
        default_out = candidate_dir / "dispatch-reviewer.md"
        values.update(
            {
                "RUN_AND_EXPECTED": (
                    f"{extract_run_expectations(match.body)}\n\n"
                    f"在复核回报中注明实际复核的候选 {markdown_code(candidate)}。"
                    "主执行者在回填复核结论前核对该 ID 与当前任务记录一致。"
                ),
                "CANDIDATE": candidate,
                "MANIFEST_PATH": str(manifest_path),
                "REVIEW_PATH": str(review_path),
                "SNAPSHOT_DIR": str(snapshot_dir),
            }
        )
        result.update(
            {
                "candidate": candidate,
                "manifest": str(manifest_path),
                "review": str(review_path),
                "snapshot": str(snapshot_dir),
            }
        )

    if not template_path.is_file():
        raise CandidateError(f"派发模板不存在: {template_path}")
    rendered = fill_placeholders(template_path.read_text(encoding="utf-8"), values)

    if pending_result is not None:
        write_result_template(pending_result, args.task, base, extract_run_commands(match.body))

    out_path = Path(args.out).resolve() if args.out else default_out
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_bytes((rendered.rstrip("\n") + "\n").encode("utf-8"))
    result["dispatch"] = str(out_path)
    return result


def _record_text(value: object, label: str, *, allow_angle: bool = True) -> str:
    if not isinstance(value, str) or not value.strip():
        raise CandidateError(f"{label} 必须是非空字符串。")
    text = value.strip()
    if "\n" in text or "\r" in text:
        raise CandidateError(f"{label} 必须是单行文本。")
    if not allow_angle and re.search(r"[<>]", text):
        raise CandidateError(f"{label} 不能包含尖括号占位符。")
    return text


def record_field_pattern(label: str) -> re.Pattern[str]:
    return re.compile(r"^([ \t]*-[ \t]*" + re.escape(label) + r"[：:])([^\n]*)$", re.MULTILINE)


def recorded_task_candidate(task_block: str, task_id: str) -> str:
    fields = list(record_field_pattern("复核候选").finditer(strip_comments(mask_fenced_code(task_block))))
    if len(fields) != 1:
        raise CandidateError(f"Task {task_id} 的规范证据缺少唯一的复核候选字段。")
    return fields[0].group(2).strip().strip("`").strip()


def has_review_value(value: str) -> bool:
    value = value.strip().strip("`").strip()
    return value not in {"", "-", "—", "待复核", "无"} and re.fullmatch(r"<[^<>]+>", value) is None


def has_review_evidence(task_block: str) -> bool:
    block = strip_comments(mask_fenced_code(task_block))
    if re.search(r"^[ \t]*-[ \t]+\[[xX]\][ \t]+\*\*Step [34][：:]", block, re.MULTILINE):
        return True

    _, _, section = block.partition("**规范证据**")
    if any(has_review_value(match.group(2)) for match in record_field_pattern("复核者").finditer(section)):
        return True

    for line in section.splitlines():
        if not line.lstrip().startswith("|"):
            continue
        cells = [cell.strip() for cell in line.strip().strip("|").split("|", 2)]
        if len(cells) < 3 or cells[0] in {"条款", "规则条款"} or re.fullmatch(r":?-{2,}:?", cells[0]):
            continue
        if any(has_review_value(cell) for cell in cells[1:]):
            return True
    return False


@dataclass(frozen=True)
class RecordUpdate:
    path: Path
    original: bytes
    updated: bytes
    result: Dict[str, object]


def implementer_result_path(repo: Path, change_dir: Path, args: argparse.Namespace) -> Path:
    if args.result:
        return Path(args.result).resolve()
    return task_scratch_dir(repo, change_dir, args.task) / "implementer-result.json"


def build_record_update(
    args: argparse.Namespace,
    *,
    report_data: Optional[Dict[str, object]] = None,
    tasks_raw: Optional[bytes] = None,
) -> RecordUpdate:
    repo = discover_repo()
    change_dir, change_rel = resolve_change_dir(repo, args.change_dir)
    manifest_path = resolve_manifest_path(args.manifest)
    manifest = load_manifest(manifest_path)
    if str(manifest.get("task")) != args.task:
        raise CandidateError(
            f"manifest 属于 Task {manifest.get('task')}，不是请求的 Task {args.task}。"
        )
    if str(manifest.get("change_path", "")).strip("/") != change_rel.strip("/"):
        raise CandidateError(
            f"manifest 的变更目录 {manifest.get('change_path')!r} 与 --change-dir 不一致。"
        )
    candidate = validate_manifest_candidate(repo, manifest)

    tasks_path = change_dir / "tasks.md"
    raw = tasks_path.read_bytes() if tasks_raw is None else tasks_raw
    has_bom = raw.startswith(b"\xef\xbb\xbf")
    decoded = raw.decode("utf-8-sig")
    newline = "\r\n" if "\r\n" in decoded else "\n"
    text = decoded.replace("\r\n", "\n")
    match = find_task_block(text, args.task)
    original_block = match.text
    previous_candidate = recorded_task_candidate(original_block, args.task)
    if previous_candidate != candidate and has_review_evidence(original_block):
        raise CandidateError(
            f"Task {args.task} 的复核候选变化，旧复核证据仍在。"
            "请先撤回复核者、逐条复核结论与证据以及复核/提交勾选，再为新候选记录结果并重新送审。"
        )

    if report_data is None:
        report_data = read_implementer_result(implementer_result_path(repo, change_dir, args), args.task)
    if "base" in report_data and report_data["base"] != manifest["base"]:
        raise CandidateError(f"实现结果记录的固定基线与候选基线 {manifest['base']} 不一致。")
    if report_data.get("candidate") != candidate:
        raise CandidateError(
            f"实现结果记录的 candidate 缺失或与候选 {candidate} 不一致。"
            "请核对受测候选并更新定向验证证据。"
        )
    implementer = _record_text(report_data.get("implementer"), "implementer", allow_angle=False)
    if "`" in implementer or "|" in implementer:
        raise CandidateError("implementer 不能包含反引号或竖线。")
    raw_commands = report_data.get("commands")
    if not isinstance(raw_commands, list) or not raw_commands:
        raise CandidateError("实现结果记录必须包含至少一条 commands 命令结果。")

    evidence_lines: List[str] = []
    for index, raw_command in enumerate(raw_commands, start=1):
        if not isinstance(raw_command, dict):
            raise CandidateError(f"commands[{index}] 必须是 JSON 对象。")
        command = _record_text(raw_command.get("command"), f"commands[{index}].command")
        exit_code = raw_command.get("exit_code")
        if not isinstance(exit_code, int) or isinstance(exit_code, bool):
            raise CandidateError(f"commands[{index}].exit_code 必须是整数。")
        evidence = raw_command.get("evidence")
        if not isinstance(evidence, list) or not evidence:
            raise CandidateError(f"commands[{index}].evidence 必须是非空位置列表。")
        locations = [
            _record_text(item, f"commands[{index}].evidence", allow_angle=False)
            for item in evidence
        ]
        rendered_locations = "、".join(markdown_code(item) for item in locations)
        evidence_lines.append(
            "**行为证据**：命令 "
            f"{markdown_code(command)}；退出码 {exit_code}；"
            f"证据位置 {rendered_locations}。"
        )

    trailing = original_block[len(original_block.rstrip("\n")) :]
    core = original_block[: len(original_block) - len(trailing)]
    lines = core.split("\n")
    behavior_pattern = re.compile(r"^([ \t]*-[ \t]*)\*\*行为证据\*\*[：:]")
    positions = [
        index for index, line in enumerate(mask_fenced_code(core).split("\n"))
        if behavior_pattern.match(line)
    ]
    if not positions:
        raise CandidateError(f"Task {args.task} 缺少 **行为证据** 字段。")
    start = positions[0]
    prefix = behavior_pattern.match(lines[start]).group(1)
    for index in reversed(positions):
        del lines[index]
    lines[start:start] = [prefix + line for line in evidence_lines]
    new_core = "\n".join(lines)

    for label, value in (("实现者", f"`{implementer}`"), ("复核候选", f"`{candidate}`")):
        fields = list(record_field_pattern(label).finditer(mask_fenced_code(new_core)))
        if len(fields) != 1:
            raise CandidateError(f"Task {args.task} 的规范证据缺少唯一的 {label} 字段。")
        field_match = fields[0]
        new_core = new_core[:field_match.end(1)] + value + new_core[field_match.end():]

    new_text = text[: match.start] + new_core + trailing + text[match.end :]
    encoded = new_text.replace("\n", newline)
    if has_bom:
        encoded = "\ufeff" + encoded
    result = {
        "task": args.task,
        "tasks_path": str(tasks_path),
        "candidate": candidate,
        "implementer": implementer,
        "commands": len(raw_commands),
    }
    return RecordUpdate(tasks_path, raw, encoded.encode("utf-8"), result)


def write_record_update(update: RecordUpdate) -> None:
    if update.path.read_bytes() != update.original:
        raise CandidateError("tasks.md 在准备回填期间发生变化。请重新核对任务后重试。")
    if update.updated == update.original:
        return

    # Replace the record only after the full updated file can be written.
    with tempfile.NamedTemporaryFile(dir=update.path.parent, prefix=".sdd-record-", delete=False) as stream:
        temporary = Path(stream.name)
    try:
        temporary.write_bytes(update.updated)
        temporary.chmod(stat.S_IMODE(update.path.stat().st_mode))
        if update.path.read_bytes() != update.original:
            raise CandidateError("tasks.md 在准备回填期间发生变化。请重新核对任务后重试。")
        os.replace(temporary, update.path)
    finally:
        temporary.unlink(missing_ok=True)


def record_command(args: argparse.Namespace) -> Dict[str, object]:
    update = build_record_update(args)
    write_record_update(update)
    return update.result


def prepare_review_command(args: argparse.Namespace) -> Dict[str, object]:
    repo = discover_repo()
    change_dir, _ = resolve_change_dir(repo, args.change_dir)
    report_path = implementer_result_path(repo, change_dir, args)
    report = read_implementer_result(report_path, args.task)
    base = resolve_result_base(repo, args.base, report, use_head=False)
    head = git_text(repo, ["rev-parse", "--verify", "HEAD"])
    if head != base:
        raise CandidateError(
            f"当前 HEAD {head} 与任务固定基线 {base} 不一致。请在任务基线对应的工作树送审。"
        )

    tasks_path = change_dir / "tasks.md"
    tasks_raw = tasks_path.read_bytes()
    snapshot = snapshot_command(argparse.Namespace(
        change_dir=args.change_dir, task=args.task, base=base, out=None, id_only=False,
    ), tasks_text=tasks_raw.decode("utf-8-sig"))
    update = build_record_update(argparse.Namespace(
        change_dir=args.change_dir, task=args.task, manifest=snapshot["manifest"], result=args.result,
    ), report_data=report, tasks_raw=tasks_raw)
    if tasks_path.read_bytes() != tasks_raw:
        raise CandidateError("tasks.md 在准备回填期间发生变化。请重新核对任务后重试。")
    dispatch = dispatch_command(argparse.Namespace(
        change_dir=args.change_dir, task=args.task, role="reviewer", base=None,
        manifest=snapshot["manifest"], out=None,
    ), tasks_text=update.updated.decode("utf-8-sig").replace("\r\n", "\n"))
    if git_text(repo, ["rev-parse", "--verify", "HEAD"]) != base:
        raise CandidateError("准备复核材料期间 HEAD 已变化。请在任务基线对应的工作树重新送审。")
    write_record_update(update)
    return {**snapshot, **update.result, "dispatch": dispatch["dispatch"]}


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
    snapshot_output = snapshot.add_mutually_exclusive_group()
    snapshot_output.add_argument("--out", help="Output directory (default: .superpowers/sdd/<change>/task-<id>/candidate-<sha>)")
    snapshot_output.add_argument("--id-only", action="store_true", help="Compute the candidate ID without writing review files.")
    snapshot.add_argument("--json", action="store_true", help="Print machine-readable result")
    snapshot.set_defaults(func=snapshot_command)

    dispatch = subparsers.add_parser(
        "dispatch", help="Render an implementer or reviewer dispatch packet from the exact Task block."
    )
    dispatch.add_argument("--change-dir", required=True, help="OpenSpec change directory containing tasks.md")
    dispatch.add_argument("--task", required=True, help="Task id from '### Task <id>:'")
    dispatch.add_argument("--role", required=True, choices=("implementer", "reviewer"))
    dispatch.add_argument("--manifest", help="snapshot manifest.json; required for --role reviewer")
    dispatch.add_argument("--base", help="Git revision to pin for implementer dispatch (default: HEAD or existing pin)")
    dispatch.add_argument("--out", help="Dispatch file path (default: task scratch or candidate directory)")
    dispatch.add_argument("--json", action="store_true", help="Print machine-readable result")
    dispatch.set_defaults(func=dispatch_command)

    record = subparsers.add_parser(
        "record", help="Apply candidate id, command results, and evidence locations to the Task block."
    )
    record.add_argument("--change-dir", required=True, help="OpenSpec change directory containing tasks.md")
    record.add_argument("--task", required=True, help="Task id from '### Task <id>:'")
    record.add_argument("--manifest", required=True, help="manifest.json written by snapshot")
    record.add_argument("--result", help="implementer result JSON (default: task scratch implementer-result.json)")
    record.add_argument("--json", action="store_true", help="Print machine-readable result")
    record.set_defaults(func=record_command)

    prepare = subparsers.add_parser("prepare-review", help="Snapshot, record, and prepare independent review.")
    prepare.add_argument("--change-dir", required=True, help="OpenSpec change directory containing tasks.md")
    prepare.add_argument("--task", required=True, help="Task id from '### Task <id>:'")
    prepare.add_argument("--base", help="Pinned baseline override for a legacy result without a base")
    prepare.add_argument("--result", help="Implementer result JSON (default: task scratch implementer-result.json)")
    prepare.add_argument("--json", action="store_true", help="Print machine-readable result")
    prepare.set_defaults(func=prepare_review_command)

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
    except (CandidateError, OSError) as exc:
        print(f"错误：{exc}", file=sys.stderr)
        return 1
    if args.json:
        print(json.dumps(result, ensure_ascii=False))
    elif args.command == "snapshot":
        print(result["candidate"] if args.id_only else f"候选：{result['candidate']}")
        if not args.id_only:
            print(f"基线：{result['base']}")
            print(f"审查包：{result['review']}")
            print(f"候选文件快照：{result['snapshot']}")
            print(f"manifest：{result['manifest']}")
    elif args.command == "dispatch":
        print(f"派发材料：{result['dispatch']}")
        if "result" in result:
            print(f"实现结果记录：{result['result']}")
        if "candidate" in result:
            print(f"候选：{result['candidate']}")
    elif args.command == "record":
        print(
            f"已回填：{result['tasks_path']}（候选 {result['candidate']}，"
            f"{result['commands']} 条命令）"
        )
    elif args.command == "prepare-review":
        print(f"候选：{result['candidate']}（基线 {result['base']}）")
        print(f"审查者派发材料：{result['dispatch']}")
        print(f"manifest：{result['manifest']}")
    else:
        print(
            f"✓ 提交 {result['commit']} 与已复核候选 {result['candidate']} 一致"
            f"（{result['verified_paths']} 个声明路径）"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
