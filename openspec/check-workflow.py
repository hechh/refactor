#!/usr/bin/env python3
"""Cross-platform workflow structure checker.

Usage:
    python openspec/check-workflow.py [--change-dir DIR] [--before-propose] [--require-implementation]
"""

from __future__ import annotations

import argparse
import re
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import List, Optional, Sequence


SKELETON_RE = re.compile(
    r"^[ \t]*<!-- workflow-skeleton -->\r?\n(.*?)^[ \t]*<!-- /workflow-skeleton -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
PLACEMENT_RE = re.compile(
    r"^[ \t]*<!-- workflow-placement -->\r?\n(.*?)^[ \t]*<!-- /workflow-placement -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
PATH_RE = re.compile(r"^[\w.-]+(?:/[\w.-]+)*/?$")
TASK_RE = re.compile(
    r"^### Task ([A-Za-z0-9.]+):[^\r\n]*\r?\n(.*?)(?=^### Task |\Z)",
    re.MULTILINE | re.DOTALL,
)
REVIEW_RE = re.compile(r"^## Review Focus[ \t]*\r?\n(.*?)(?=^## |\Z)", re.MULTILINE | re.DOTALL)
RUN_RE = re.compile(r"^\s*Run:\s*`([^`]+)`", re.MULTILINE)
CODESPAN_RE = re.compile(r"`([^`]+)`")
ATTRIBUTION_RE = re.compile(
    r"^[ \t]*<!-- module-attribution -->\r?\n(.*?)^[ \t]*<!-- /module-attribution -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
DDD_SCOPE_RE = re.compile(
    r"^[ \t]*<!-- ddd-scope -->\r?\n(.*?)^[ \t]*<!-- /ddd-scope -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
CHANGE_TYPE_RE = re.compile(r"<!--\s*change-type:\s*(code|governance|docs)\s*-->")
ID_RE = re.compile(r"\b(?:R|BR|AC)-\d+\b")
RULE_ID_RE = re.compile(r"\b(?:BR|AC)-\d+\b")
R_ID_RE = re.compile(r"\bR-\d+\b")
VERIFY_RE = re.compile(r"^## 验证[ \t]*\r?\n(.*?)(?=^## |\Z)", re.MULTILINE | re.DOTALL)


@dataclass
class Entry:
    role: str
    path: str
    existence: str


def read_text(path: Path) -> str:
    # utf-8-sig accepts files with or without a BOM.
    return path.read_text(encoding="utf-8-sig")


def get_record(text: str, key: str) -> str:
    pattern = re.compile(
        r"^<!--[ \t]*" + re.escape(key) + r":[ \t]*([^<>\r\n]+?)[ \t]*-->[ \t]*\r?$",
        re.MULTILINE,
    )
    matches = pattern.findall(text)
    return matches[0].strip() if len(matches) == 1 else ""


def table_rows(block: str) -> List[str]:
    return [line for line in block.strip().splitlines() if line.strip().startswith("|")]


def strip_comments(text: str) -> str:
    return re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)


def get_change_type(directory: Path) -> str:
    tasks_path = directory / "tasks.md"
    if not tasks_path.is_file():
        return ""
    match = CHANGE_TYPE_RE.search(read_text(tasks_path))
    return match.group(1) if match else ""


def in_scope_ids(baseline: str) -> List[str]:
    match = re.search(
        r"纳入范围[^\n]*\n(.*?)(?=明确排除|风险与冲突|^## )",
        baseline,
        re.MULTILINE | re.DOTALL,
    )
    return sorted(set(R_ID_RE.findall(match.group(1)))) if match else []


def test_skeleton(root: Path, failures: List[str]) -> List[Entry]:
    sections: List[str] = []
    rules_dir = root / ".agents" / "rules"
    for path in sorted(rules_dir.glob("*.md")):
        sections.extend(SKELETON_RE.findall(read_text(path)))

    if len(sections) != 1:
        failures.append("Expected exactly one bounded workflow skeleton block.")
        return []

    rows = table_rows(sections[0])
    if len(rows) < 3:
        failures.append("Workflow skeleton needs a header, a separator and at least one role row.")
        return []
    if not re.match(r"^\s*\|\s*:?-{3,}", rows[1]):
        failures.append("Workflow skeleton is missing its table separator row.")
        return []

    columns = len(rows[0].strip().strip("|").split("|"))
    if columns < 4:
        failures.append("Workflow skeleton header must declare role, path, existence and evolution columns.")
        return []
    if len(rows[1].strip().strip("|").split("|")) != columns:
        failures.append("Workflow skeleton separator does not match the header column count.")
        return []

    entries: List[Entry] = []
    seen_roles = set()
    seen_paths = set()
    required = 0

    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) != columns:
            failures.append(f"Malformed skeleton row (expected {columns} columns): {row}")
            continue
        match = re.match(r"^\s*\|\s*([^|]+?)\s*\|\s*([^|]+?)\s*\|\s*(required|on-demand)\s*\|", row)
        if not match:
            failures.append(f"Malformed skeleton row: {row}")
            continue
        role = match.group(1).strip()
        paths_cell = match.group(2)
        existence = match.group(3)

        role_key = role.casefold()
        if role_key in seen_roles:
            failures.append(f"Duplicate skeleton role: {role}")
        seen_roles.add(role_key)

        paths = CODESPAN_RE.findall(paths_cell)
        if not paths:
            failures.append(f"Missing code-formatted path: {row}")
        for raw in paths:
            relative = raw.strip()
            if re.search(r"[<>]", relative):
                failures.append(
                    "Skeleton paths are top-level anchors; move placeholders into the evolution column: "
                    + relative
                )
                continue
            if not PATH_RE.fullmatch(relative) or ".." in relative.split("/"):
                failures.append(f"Expected a concrete repository-relative path: {relative}")
                continue
            path_key = relative.casefold()
            if path_key in seen_paths:
                failures.append(f"Duplicate skeleton path: {relative}")
            seen_paths.add(path_key)
            entries.append(Entry(role=role, path=relative, existence=existence))
            if existence == "required":
                required += 1

    if required == 0:
        failures.append("No required implementation anchors declared in the skeleton.")
    return entries


def resolve_path_entry(path: str, entries: Sequence[Entry]) -> Optional[Entry]:
    probe = path.rstrip("/")
    best: Optional[Entry] = None
    best_length = -1
    for entry in entries:
        anchor = entry.path.rstrip("/")
        is_directory_anchor = entry.path.endswith("/")
        hit = probe == anchor or (is_directory_anchor and probe.startswith(anchor + "/"))
        if hit and len(anchor) > best_length:
            best_length = len(anchor)
            best = entry
    return best


def test_placement(design: str, skeleton: Sequence[Entry], failures: List[str]) -> None:
    blocks = PLACEMENT_RE.findall(design)
    if len(blocks) != 1:
        failures.append("Design must contain exactly one bounded workflow-placement block.")
        return
    if not skeleton:
        return

    rows = table_rows(blocks[0])
    if len(rows) < 3:
        failures.append(
            'Placement table needs a header, a separator and at least one row (use a "-" row when no path changes).'
        )
        return
    if not re.match(r"^\s*\|\s*:?-{3,}", rows[1]):
        failures.append("Placement table is missing its separator row.")
        return

    columns = len(rows[0].strip().strip("|").split("|"))
    if columns < 5:
        failures.append("Placement table header must declare artifact, role, path, rule and change columns.")
        return
    if len(rows[1].strip().strip("|").split("|")) != columns:
        failures.append("Placement table separator does not match the header column count.")
        return

    known_roles = {entry.role.casefold() for entry in skeleton}

    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) != columns:
            failures.append(f"Malformed placement row (expected {columns} columns): {row}")
            continue
        role = cells[1].strip().strip("`")
        path_cell = cells[2]

        if role == "-":
            for raw in CODESPAN_RE.findall(path_cell):
                if raw.strip() != "-":
                    failures.append('The "-" placement row must not carry a real path.')
            continue

        paths = CODESPAN_RE.findall(path_cell)
        if not paths:
            failures.append(f"Placement row has no code-formatted path: {row}")
            continue
        if role.casefold() not in known_roles:
            failures.append(f"Unknown role in placement row: {role}")
            continue

        for raw in paths:
            relative = raw.strip()
            if relative == "-":
                continue
            if re.search(r"[<>]", relative):
                failures.append(f"Placeholder path must be replaced with a real path: {relative}")
                continue
            if (
                relative.startswith("/")
                or "\\" in relative
                or ".." in relative.split("/")
                or not PATH_RE.fullmatch(relative)
            ):
                failures.append(f"Expected a concrete repository-relative path in placement row: {relative}")
                continue
            resolved = resolve_path_entry(relative, skeleton)
            if resolved is None:
                failures.append(f"Placement path does not belong to any skeleton role: {relative}")
            elif resolved.role != role:
                failures.append(
                    f"Placement path '{relative}' belongs to role '{resolved.role}', not '{role}'."
                )
            elif relative.endswith("/") and not resolved.path.endswith("/"):
                failures.append(f"File anchor cannot be used as a directory path: {relative}")


def test_ddd_scope(annex: str, skeleton: Sequence[Entry], failures: List[str]) -> None:
    blocks = DDD_SCOPE_RE.findall(annex)
    if len(blocks) != 1:
        failures.append("DDD annex must contain exactly one bounded ddd-scope block.")
        return
    rows = table_rows(blocks[0])
    if len(rows) < 3:
        failures.append("ddd-scope needs a header, a separator and at least one business module row.")
        return
    if not re.match(r"^\s*\|\s*:?-{3,}", rows[1]):
        failures.append("ddd-scope is missing its table separator row.")
        return
    columns = len(rows[0].strip().strip("|").split("|"))
    if columns < 3:
        failures.append("ddd-scope header must declare module, path and design scope columns.")
        return
    if len(rows[1].strip().strip("|").split("|")) != columns:
        failures.append("ddd-scope separator does not match the header column count.")
        return
    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) != columns:
            failures.append(f"Malformed ddd-scope row (expected {columns} columns): {row}")
            continue
        module = cells[0].strip().strip("`")
        paths = CODESPAN_RE.findall(cells[1])
        if not module or re.search(r"[<>]", module) or not paths:
            failures.append(f"ddd-scope row must name a module and a code-formatted path: {row}")
            continue
        for raw in paths:
            relative = raw.strip()
            if relative in {"", "-"}:
                continue
            if re.search(r"[<>]", relative):
                failures.append(f"ddd-scope path still contains a placeholder: {relative}")
                continue
            entry = resolve_path_entry(relative, skeleton)
            if entry is None:
                failures.append(f"ddd-scope path does not belong to any skeleton role: {relative}")
            elif entry.role.casefold() != "业务模块".casefold():
                failures.append(f"ddd-scope path must belong to a business module: {relative}")
            elif not relative.rstrip("/").startswith("internal/module/"):
                failures.append(f"ddd-scope path must be under internal/module/: {relative}")


def has_platform_only_placement(design: str, skeleton: Sequence[Entry]) -> bool:
    """Return True when the placement table proves a code change touches no business module or contract."""
    blocks = PLACEMENT_RE.findall(design)
    if len(blocks) != 1:
        return False
    rows = table_rows(blocks[0])
    if len(rows) < 3:
        return False

    real_paths = 0
    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) < 5:
            return False
        role = cells[1].strip().strip("`")
        paths = CODESPAN_RE.findall(cells[2])
        if role == "-":
            if any(raw.strip() not in {"", "-"} for raw in paths):
                return False
            continue
        if re.search(r"[<>]", role) or not paths:
            return False
        for raw in paths:
            relative = raw.strip()
            if relative in {"", "-"}:
                continue
            if re.search(r"[<>]", relative):
                return False
            entry = resolve_path_entry(relative, skeleton)
            if entry is None:
                return False
            if entry.role.casefold() == "业务模块".casefold():
                return False
            if relative.startswith(("protobuf/proto/", "protobuf/pb/", "internal/contract/")):
                return False
            real_paths += 1
    return real_paths > 0


def test_attribution(
    design: str,
    baseline: str,
    skeleton: Sequence[Entry],
    change_type: str,
    failures: List[str],
) -> None:
    blocks = ATTRIBUTION_RE.findall(design)
    if len(blocks) != 1:
        failures.append("Design must contain exactly one bounded module-attribution block.")
        return

    status = get_record(design, "attribution-status")
    if status not in {"draft", "confirmed"}:
        failures.append("Design must record attribution-status: draft or confirmed.")
    elif status == "confirmed" and not get_record(design, "attribution-confirmation"):
        failures.append("Confirmed attribution requires attribution-confirmation.")

    rows = table_rows(blocks[0])
    if len(rows) < 3:
        failures.append("module-attribution needs a header, a separator and at least one row.")
        return
    if not re.match(r"^\s*\|\s*:?-{3,}", rows[1]):
        failures.append("module-attribution is missing its table separator row.")
        return
    columns = len(rows[0].strip().strip("|").split("|"))
    if columns < 6:
        failures.append(
            "module-attribution header must declare requirement, module/role, path, rule, change and review columns."
        )
        return
    if len(rows[1].strip().strip("|").split("|")) != columns:
        failures.append("module-attribution separator does not match the header column count.")
        return

    known_roles = {entry.role.casefold(): entry.role for entry in skeleton}
    block_ids = set(ID_RE.findall(blocks[0]))
    affected = get_record(design, "affected-modules").strip()
    name_haystack = " ".join(
        " ".join(row.strip().strip("|").split("|")[:2]) for row in rows[2:]
    ).casefold()
    if not affected:
        failures.append(
            "Design must record affected-modules (use 无 for governance/docs or platform-only code)."
        )
    elif affected.casefold() not in {"无", "-", "none"}:
        for name in re.split(r"[,，、]", affected):
            name = name.strip().strip("`")
            if name and not re.search(
                r"(?<![\w])" + re.escape(name.casefold()) + r"(?![\w])",
                name_haystack,
            ):
                failures.append(f"affected module is missing from module-attribution: {name}")

    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) != columns:
            failures.append(f"Malformed module-attribution row (expected {columns} columns): {row}")
            continue
        requirement = cells[0].strip().strip("`")
        role_raw = cells[1].strip().strip("`")
        path_cell = cells[2]
        basis = cells[3].strip()
        change = cells[4].strip()
        review = cells[5].strip()
        if not requirement or not role_raw or not basis or not change or not review:
            failures.append(f"module-attribution row is missing a required cell: {row}")
            continue

        role_key = re.split(r"[（(]", role_raw)[0].strip()
        known_role = known_roles.get(role_key.casefold())
        is_module_row = known_role is None
        paths = CODESPAN_RE.findall(path_cell)
        if path_cell.strip() == "-":
            paths = []
        elif not paths:
            failures.append(f"module-attribution row has no code-formatted path: {row}")
            continue

        for raw in paths:
            relative = raw.strip()
            if relative in {"", "-"}:
                continue
            if re.search(r"[<>]", relative):
                failures.append(f"module-attribution path still contains a placeholder: {relative}")
                continue
            entry = resolve_path_entry(relative, skeleton)
            if entry is None:
                failures.append(f"module-attribution path does not belong to any skeleton role: {relative}")
            elif is_module_row and entry.role.casefold() != "业务模块".casefold():
                failures.append(f"Module row path must belong to a business module: {relative}")
            elif not is_module_row and entry.role.casefold() != role_key.casefold():
                failures.append(f"Module-attribution path '{relative}' does not match role '{role_key}'.")

    if change_type == "code":
        baseline_ids = sorted(set(RULE_ID_RE.findall(baseline)) | set(in_scope_ids(baseline)))
        missing = [item for item in baseline_ids if item not in block_ids]
        if missing:
            failures.append("module-attribution does not cover baseline IDs: " + ", ".join(missing))
        if affected.casefold() in {"无", "-", "none"} and not has_platform_only_placement(
            design, skeleton
        ):
            failures.append(
                "change-type: code with affected-modules 无 requires a platform-only placement table: "
                "at least one real path, no internal/module/ path, and no protobuf/ or internal/contract/ path."
            )


def test_plan_format(directory: Path, failures: List[str], warnings: List[str]) -> None:
    tasks_path = directory / "tasks.md"
    if not tasks_path.is_file():
        return
    text = read_text(tasks_path)

    if not re.search(r"<!--\s*plan-format:\s*v2\s*-->", text):
        warnings.append(
            "tasks.md uses legacy format; new changes must include <!-- plan-format: v2 --> and ### Task sections."
        )
        return

    change_type = get_change_type(directory)
    if not change_type:
        failures.append("tasks.md must record <!-- change-type: code|governance|docs -->.")
        change_type = "code"

    if not re.search(r"^## 验证[ \t]*\r?$", text, re.MULTILINE):
        failures.append('tasks.md must contain a "## 验证" section.')
    else:
        verify = VERIFY_RE.search(text)
        body = strip_comments(verify.group(1)).strip() if verify else ""
        if change_type == "code":
            if "acceptance.md" not in body or "见" not in body:
                failures.append('tasks.md "## 验证" must say 验证：见 acceptance.md for code changes.')
        elif not body:
            failures.append('tasks.md "## 验证" must record a conclusion for governance/docs changes.')

    review = REVIEW_RE.search(text)
    if not review:
        failures.append('tasks.md must contain a "## Review Focus" section.')
    else:
        bullets = [
            line
            for line in review.group(1).splitlines()
            if re.match(r"^\s*-\s+\S", line) and "<!--" not in line
        ]
        if not bullets:
            failures.append("tasks.md Review Focus must contain at least one concrete item.")

    tasks = list(TASK_RE.finditer(text))
    if not tasks:
        failures.append('tasks.md must contain at least one "### Task <id>: <name>" section.')
        return

    for task in tasks:
        task_id = task.group(1)
        block = task.group(2)
        if "**Files:**" not in block:
            failures.append(f"Task {task_id} is missing **Files:**.")
        if "**Interfaces:**" not in block:
            failures.append(f"Task {task_id} is missing **Interfaces:**.")
        if not re.search(r"^\s*- \[[ x]\]", block, re.MULTILINE):
            failures.append(f"Task {task_id} has no checklist steps.")
        if not re.search(r"^\s*- \[[ x]\] \*\*Step 0:", block, re.MULTILINE):
            failures.append(f"Task {task_id} must start with Step 0 as a checklist item.")
        code_step0 = (
            "IMPLEMENTATION" in block
            and "项目规范" in block
            and "代码规范" in block
        )
        governance_step0 = "治理" in block and "AGENTS.md" in block
        if change_type == "code" and not code_step0:
            failures.append(f"Task {task_id} Step 0 must name IMPLEMENTATION and the project/code rules.")
        if change_type in {"governance", "docs"} and not governance_step0:
            failures.append(f"Task {task_id} Step 0 must name the governance stage and AGENTS.md.")
        if "写前读规" not in block:
            failures.append(f"Task {task_id} is missing the pre-read rules step.")
        if "写后检查" not in block:
            failures.append(f"Task {task_id} is missing the post-write check step.")

        runs = RUN_RE.findall(block)
        if not runs:
            failures.append(f"Task {task_id} has no executable Run: command.")
        else:
            concrete = False
            for command in runs:
                command = re.sub(r"<!--.*?-->", "", command, flags=re.DOTALL).strip()
                if command and not re.search(r"[<>]", command):
                    concrete = True
            if not concrete:
                failures.append(f"Task {task_id} Run: command is still a placeholder.")

        if not re.search(r"^\s*Expected:\s*\S", block, re.MULTILINE):
            failures.append(f"Task {task_id} has no Expected: line.")
        if not re.search(r"^\s*git commit\b", block, re.MULTILINE):
            failures.append(f"Task {task_id} has no git commit step.")

        if re.search(r"^\s*- \[x\]", block, re.MULTILINE):
            if "行为证据" not in block or "规范证据" not in block:
                failures.append(f"Task {task_id} is checked but lacks behavior/spec evidence.")
            if re.search(r"[<>]", block):
                failures.append(f"Task {task_id} is checked but still contains placeholders like <...>.")

    if change_type == "code":
        baseline_path = directory / "01-requirements-baseline.md"
        if baseline_path.is_file():
            baseline = read_text(baseline_path)
            baseline_ids = sorted(set(RULE_ID_RE.findall(baseline)))
            acceptance_path = directory / "acceptance.md"
            acceptance = read_text(acceptance_path) if acceptance_path.is_file() else ""
            haystack = strip_comments(text) + "\n" + strip_comments(acceptance)
            missing = [item for item in baseline_ids if item not in haystack]
            if missing:
                failures.append(
                    "Code change does not cover baseline IDs in tasks/acceptance: " + ", ".join(missing)
                )

        design_path = directory / "design.md"
        if design_path.is_file():
            design = read_text(design_path)
            task_paths = [raw.strip() for raw in CODESPAN_RE.findall(text)]
            for block in PLACEMENT_RE.findall(design):
                rows = table_rows(block)
                if len(rows) < 3:
                    continue
                for row in rows[2:]:
                    cells = row.strip().strip("|").split("|")
                    if len(cells) < 5:
                        continue
                    if cells[1].strip().strip("`") == "-":
                        continue
                    for raw in CODESPAN_RE.findall(cells[2]):
                        relative = raw.strip()
                        if relative in {"", "-"}:
                            continue
                        if relative.endswith("/"):
                            matched = any(item.startswith(relative) for item in task_paths)
                        else:
                            matched = relative in task_paths
                        if not matched:
                            failures.append(
                                f"Placement path is not copied into tasks.md: {relative}"
                            )


def test_run_mode(
    root: Path,
    directory: Path,
    failures: List[str],
    warnings: List[str],
    require_acceptance: bool = False,
) -> None:
    baseline_path = directory / "01-requirements-baseline.md"
    if not baseline_path.is_file():
        return
    baseline = read_text(baseline_path)
    mode = get_record(baseline, "run-mode")
    if not mode:
        warnings.append("baseline has no run-mode; treated as legacy production.")
        return
    if mode not in {"production", "validation", "autonomous"}:
        failures.append(f"Unknown run-mode: {mode}")
        return

    version_path = root / ".agents" / "rules" / "VERSION"
    current_version = read_text(version_path).strip() if version_path.is_file() else ""
    if not current_version:
        failures.append("Missing .agents/rules/VERSION.")
    else:
        recorded_version = get_record(baseline, "ruleset-version")
        if not recorded_version:
            failures.append("baseline must record ruleset-version from .agents/rules/VERSION.")
        elif recorded_version != current_version:
            if mode == "validation":
                failures.append(
                    f"Ruleset changed during validation run: recorded {recorded_version}, current {current_version}."
                )
            else:
                warnings.append(
                    f"Ruleset version differs: recorded {recorded_version}, current {current_version}."
                )

    authorization = get_record(baseline, "run-authorization")
    if mode == "validation" and not authorization:
        failures.append("validation run requires a non-placeholder run-authorization.")

    acceptance_path = directory / "acceptance.md"
    change_type = get_change_type(directory)
    if require_acceptance and change_type == "code":
        if not acceptance_path.is_file():
            failures.append("change-type: code requires acceptance.md in the change directory.")
        else:
            acceptance = read_text(acceptance_path)
            conclusion = re.search(r"整体结论[：:]\s*(.+)", acceptance)
            if not conclusion or not strip_comments(conclusion.group(1)).strip():
                failures.append("acceptance.md must record a non-empty 整体结论.")
    if mode != "autonomous" and acceptance_path.is_file():
        acceptance_mode = get_record(read_text(acceptance_path), "acceptance-mode")
        if not acceptance_mode:
            if change_type == "code" and require_acceptance:
                failures.append("acceptance.md must record acceptance-mode for code changes.")
            else:
                warnings.append("acceptance.md has no acceptance-mode; treated as legacy.")
        elif acceptance_mode != mode:
            failures.append(f"acceptance-mode {acceptance_mode} does not match run-mode {mode}.")


def test_before_apply(
    directory: Path,
    skeleton: Sequence[Entry],
    failures: List[str],
) -> None:
    baseline_path = directory / "01-requirements-baseline.md"
    if not baseline_path.is_file():
        failures.append("01-requirements-baseline.md is required before apply.")
        return
    baseline = read_text(baseline_path)
    selection = get_record(baseline, "ddd-selection")
    annex_path = directory / "02-ddd-architecture.md"
    if selection == "enabled":
        if not annex_path.is_file():
            failures.append("DDD is enabled but the annex is missing before apply.")
        else:
            annex = read_text(annex_path)
            if get_record(annex, "ddd-annex-status") != "confirmed":
                failures.append("DDD annex must be confirmed before apply.")
            if not get_record(annex, "ddd-confirmation"):
                failures.append("DDD annex confirmation record is missing before apply.")
            test_ddd_scope(annex, skeleton, failures)
    elif selection == "disabled":
        if annex_path.is_file():
            failures.append("DDD is disabled but an annex exists before apply.")
    else:
        failures.append("Record the DDD selection before apply: enabled or disabled.")

    design_path = directory / "design.md"
    if not design_path.is_file():
        failures.append("design.md is required before apply.")
    else:
        design = read_text(design_path)
        expected = "enabled" if selection == "enabled" else "disabled"
        statuses = re.findall(r"<!--[ \t]*ddd-status:[ \t]*([^<>\r\n]*?)[ \t]*-->", design)
        if len(statuses) != 1 or statuses[0] != expected:
            failures.append(
                f"Design must declare exactly one matching DDD status before apply: {expected}."
            )
        test_placement(design, skeleton, failures)
        test_attribution(design, baseline, skeleton, get_change_type(directory), failures)
        if get_record(design, "attribution-status") != "confirmed":
            failures.append("attribution-status must be confirmed before apply.")
        elif not get_record(design, "attribution-confirmation"):
            failures.append("attribution-confirmation is required before apply.")

    if not (directory / "tasks.md").is_file():
        failures.append("tasks.md is required before apply.")
    else:
        tasks_text = read_text(directory / "tasks.md")
        if not re.search(r"<!--\s*plan-format:\s*v2\s*-->", tasks_text):
            failures.append("tasks.md must use plan-format: v2 before apply.")
        test_plan_format(directory, failures, [])


def test_change_artifacts(
    root: Path,
    directory: Path,
    skeleton: Sequence[Entry],
    before_propose: bool,
    require_acceptance: bool,
    failures: List[str],
    warnings: List[str],
) -> None:
    baseline_path = directory / "01-requirements-baseline.md"
    annex_path = directory / "02-ddd-architecture.md"
    design_path = directory / "design.md"
    has_annex = annex_path.is_file()
    has_design = design_path.is_file()

    if before_propose:
        baseline = read_text(baseline_path) if baseline_path.is_file() else ""
        if (
            get_record(baseline, "req-status") != "confirmed"
            or not get_record(baseline, "req-start")
            or not get_record(baseline, "req-confirmation")
        ):
            failures.append(
                "Confirmed requirements baseline with separate start and confirmation records is required before proposal."
            )
        selection = get_record(baseline, "ddd-selection")
        if selection not in {"enabled", "disabled"}:
            failures.append("Record the DDD selection before proposal: enabled or disabled.")
        elif selection == "enabled" and not has_annex:
            failures.append("DDD was selected but the annex is missing.")
        elif selection == "disabled" and has_annex:
            failures.append("DDD is disabled but an annex exists.")

    # A draft or confirmed annex can precede design; only a confirmed annex can feed it.
    if has_annex:
        annex = read_text(annex_path)
        state = get_record(annex, "ddd-annex-status")
        if state not in {"draft", "confirmed"} or not get_record(annex, "ddd-start"):
            failures.append("DDD annex requires a valid status and an explicit start record.")
        test_ddd_scope(annex, skeleton, failures)
        if state == "confirmed":
            if not get_record(annex, "ddd-confirmation"):
                failures.append("DDD annex confirmation record is missing.")
            for section in ("domain", "ports", "transaction", "impact"):
                if not re.search(
                    r"^<!-- ddd-annex: " + re.escape(section) + r" -->[ \t]*\r?$",
                    annex,
                    re.MULTILINE,
                ):
                    failures.append(f"DDD annex section missing: {section}")
        elif (
            before_propose
            or has_design
            or (directory / "proposal.md").is_file()
            or (directory / "tasks.md").is_file()
        ):
            failures.append("DDD annex is not confirmed; do not generate or use downstream artifacts.")

    # A revision can replace stale design output after its inputs have passed the preflight.
    if has_design and not before_propose:
        design = read_text(design_path)
        expected = "enabled" if has_annex else "disabled"
        statuses = re.findall(r"<!--[ \t]*ddd-status:[ \t]*([^<>\r\n]*?)[ \t]*-->", design)
        if len(statuses) != 1 or statuses[0] != expected:
            failures.append(f"Design must declare exactly one matching DDD status: {expected}.")
        test_placement(design, skeleton, failures)
        baseline = read_text(baseline_path) if baseline_path.is_file() else ""
        test_attribution(design, baseline, skeleton, get_change_type(directory), failures)

    test_plan_format(directory, failures, warnings)
    test_run_mode(root, directory, failures, warnings, require_acceptance)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="check-workflow.py",
        description=(
            "Check workflow skeleton, placement, attribution, DDD scope, plan format, "
            "change type/acceptance, run mode and implementation anchors."
        ),
    )
    parser.add_argument("--change-dir", dest="change_dir", help="OpenSpec change directory to inspect.")
    parser.add_argument(
        "--before-propose",
        action="store_true",
        help="Require a confirmed requirements baseline before proposal.",
    )
    parser.add_argument(
        "--before-apply",
        action="store_true",
        help="Require confirmed DDD/attribution and planned tasks before apply.",
    )
    parser.add_argument(
        "--require-acceptance",
        action="store_true",
        help="Require acceptance.md and a non-empty overall conclusion for code changes.",
    )
    parser.add_argument(
        "--require-implementation",
        action="store_true",
        help="Require every 'required' skeleton anchor to exist and be non-empty.",
    )
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(sys.argv[1:] if argv is None else argv)

    root = Path(__file__).resolve().parent.parent
    failures: List[str] = []
    warnings: List[str] = []

    skeleton = test_skeleton(root, failures)
    if args.require_implementation and skeleton:
        for entry in skeleton:
            if entry.existence != "required":
                continue
            full = root / entry.path
            is_directory = entry.path.endswith("/")
            if is_directory:
                if not full.is_dir():
                    failures.append(f"Required implementation anchor missing or wrong type: {entry.path}")
                elif not any(full.iterdir()):
                    failures.append(f"Required implementation anchor is an empty directory: {entry.path}")
            else:
                if not full.is_file():
                    failures.append(f"Required implementation anchor missing or wrong type: {entry.path}")
                elif full.stat().st_size == 0:
                    failures.append(f"Required implementation anchor is an empty file: {entry.path}")

    if args.before_propose and not args.change_dir:
        failures.append("--before-propose requires --change-dir.")
    if args.before_apply and not args.change_dir:
        failures.append("--before-apply requires --change-dir.")
    if args.before_propose and args.before_apply:
        failures.append("--before-propose and --before-apply cannot be combined.")

    if args.change_dir:
        directory = Path(args.change_dir)
        if directory.is_dir():
            if args.before_apply:
                test_before_apply(directory, skeleton, failures)
            else:
                test_change_artifacts(
                    root,
                    directory,
                    skeleton,
                    args.before_propose,
                    args.require_acceptance,
                    failures,
                    warnings,
                )
        else:
            failures.append(f"Change directory not found: {args.change_dir}")

    if failures:
        for failure in failures:
            print(failure, file=sys.stderr)
        return 1

    for warning in warnings:
        print("WARNING: " + warning, file=sys.stderr)
    if not args.require_implementation:
        print("Implementation anchors not checked; use --require-implementation for code candidates.")
    print("Workflow structure check: OK. This does not establish authorization or acceptance.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
