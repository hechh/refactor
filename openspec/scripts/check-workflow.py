#!/usr/bin/env python3
"""Cross-platform workflow structure checker.

Usage:
    python openspec/scripts/check-workflow.py [--change-dir DIR] [--require-acceptance] [--require-implementation]
    python openspec/scripts/check-workflow.py --list-clauses
    python openspec/scripts/check-workflow.py --self-test
"""

from __future__ import annotations

import argparse
import re
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Dict, List, Optional, Sequence, Tuple

# Keep checks from creating untracked files in the task worktree.
sys.dont_write_bytecode = True
from workflow_task import RUN_COMMAND_RE, TaskFilesError, iter_task_blocks, parse_files


SKELETON_RE = re.compile(
    r"^[ \t]*<!-- workflow-skeleton -->\r?\n(.*?)^[ \t]*<!-- /workflow-skeleton -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
PLACEMENT_RE = re.compile(
    r"^[ \t]*<!-- workflow-placement -->\r?\n(.*?)^[ \t]*<!-- /workflow-placement -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
CAPABILITY_OWNERSHIP_RE = re.compile(
    r"^[ \t]*<!-- capability-ownership -->\r?\n(.*?)^[ \t]*<!-- /capability-ownership -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
DESIGN_REVIEW_RE = re.compile(
    r"^[ \t]*<!-- design-review -->\r?\n(.*?)^[ \t]*<!-- /design-review -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
PATH_RE = re.compile(r"^[\w.-]+(?:/[\w.-]+)*/?$")
REVIEW_RE = re.compile(r"^## Review Focus[ \t]*\r?\n(.*?)(?=^## |\Z)", re.MULTILINE | re.DOTALL)
CODESPAN_RE = re.compile(r"`([^`]+)`")
FULL_GATE_SCRIPT_RE = re.compile(
    r"(?<![\w.-])(?:run-gates|run-workflow-gates|run-go-gates)\.sh\b",
    re.IGNORECASE,
)
FULL_GO_SCOPE_RE = re.compile(r"""(?:^|[\s"'=;(])\./\.\.\.(?=$|[\s"';&|)])""")
GO_FULL_CHECK_RE = re.compile(r"\bgo(?:\.exe)?\s+(?:test|vet|build)\b")
CLAUSES_RE = re.compile(
    r"^[ \t]*\*\*规范条款：\*\*[ \t]*\r?\n(.*?)(?=^[ \t]*\*\*Interfaces:\*\*|\Z)",
    re.MULTILINE | re.DOTALL,
)
CLAUSE_REF_RE = re.compile(
    r"《?(?:代码规范|项目规范|测试规范|验收规范|领域驱动设计规范|需求分析规范)》?"
    r"[ \t]*§[ \t]*\d+(?:\.\d+)+"
)
STEP3_RE = re.compile(
    r"^[ \t]*- \[[ x]\] \*\*Step 3:[^\r\n]*\r?\n(.*?)"
    r"(?=^[ \t]*- \[[ x]\] \*\*Step 4:|^[ \t]*- \*\*行为证据：\*\*|\Z)",
    re.MULTILINE | re.DOTALL,
)
ATTRIBUTION_RE = re.compile(
    r"^[ \t]*<!-- module-attribution -->\r?\n(.*?)^[ \t]*<!-- /module-attribution -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
DDD_SCOPE_RE = re.compile(
    r"^[ \t]*<!-- ddd-scope -->\r?\n(.*?)^[ \t]*<!-- /ddd-scope -->[ \t]*\r?$",
    re.MULTILINE | re.DOTALL,
)
CHANGE_TYPES = {"code", "governance", "docs"}
CHANGE_TYPE_METADATA_KEY = "x-change-type"
CHANGE_TYPE_METADATA_ERROR = (
    "Change metadata .openspec.yaml must record exactly one "
    "x-change-type: code|governance|docs."
)
ID_RE = re.compile(r"\b(?:R|BR|AC)-\d+\b")
RULE_ID_RE = re.compile(r"\b(?:BR|AC)-\d+\b")
R_ID_RE = re.compile(r"\bR-\d+\b")
VERIFY_RE = re.compile(r"^## 验证[ \t]*\r?\n(.*?)(?=^## |\Z)", re.MULTILINE | re.DOTALL)
PLAN_FORMAT_RE = re.compile(r"<!--\s*plan-format:\s*(v[23])\s*-->")
TREE_CANDIDATE_POLICY_RE = re.compile(r"<!--\s*sdd-candidate-format:\s*tree\s*-->")
HEADING_RE = re.compile(r"^(#{2,3})[ \t]+(\d+(?:\.\d+)?)\.?[ \t]+(.+?)[ \t]*$")
NUMBERED_ITEM_RE = re.compile(r"^(\d+)\.[ \t]+(.*)$")
NORM_EVIDENCE_RE = re.compile(
    r"^[ \t]*-[ \t]*\*\*规范证据\*\*[：:](.*?)"
    r"(?=^[ \t]*-[ \t]*\*\*(?!规范证据)[^*\n]+\*\*[：:]|^## |\Z)",
    re.MULTILINE | re.DOTALL,
)
TREE_CANDIDATE_RE = re.compile(r"^tree:(?:[0-9a-f]{40}|[0-9a-f]{64})$")
ACCEPTANCE_DIRECTIVE_RE = re.compile(r"验证\s*[：:]\s*见\s*`?acceptance\.md`?")


@dataclass
class Entry:
    role: str
    path: str
    existence: str


@dataclass(frozen=True)
class Clause:
    rule: str
    number: str
    title: str
    citable: bool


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


def clean_clause_title(text: str) -> str:
    text = re.sub(r"\*\*|`", "", text)
    text = re.sub(r"^\s*[-*]\s+", "", text)
    return re.sub(r"\s+", " ", text).strip()


def is_clause_descendant(child: str, parent: str) -> bool:
    child_parts = child.split(".")
    parent_parts = parent.split(".")
    return len(child_parts) > len(parent_parts) and child_parts[: len(parent_parts)] == parent_parts


def parse_rule_file(rule: str, text: str) -> Dict[str, Clause]:
    headings: Dict[str, str] = {}
    items: Dict[str, List[str]] = {}
    current: Optional[str] = None
    in_fence = False
    for line in text.splitlines():
        stripped = line.lstrip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        heading = HEADING_RE.match(line)
        if heading:
            current = heading.group(2)
            headings[current] = heading.group(3).strip()
            items.setdefault(current, [])
            continue
        if re.match(r"^#{2,3}\s+", line):
            current = None
            continue
        item = NUMBERED_ITEM_RE.match(line)
        if item and current is not None:
            items[current].append(clean_clause_title(item.group(2)))

    clauses: Dict[str, Clause] = {}
    for number, title in headings.items():
        has_children = any(
            other != number and is_clause_descendant(other, number) for other in headings
        )
        if has_children:
            clauses[number] = Clause(rule, number, title, True)
            continue
        values = items.get(number, [])
        if values:
            clauses[number] = Clause(rule, number, title, False)
            for index, value in enumerate(values, start=1):
                child = f"{number}.{index}"
                clauses[child] = Clause(rule, child, value, True)
        else:
            clauses[number] = Clause(rule, number, title, True)
    return clauses


def load_rule_clauses(root: Optional[Path] = None) -> Dict[str, Dict[str, Clause]]:
    base = root or Path(__file__).resolve().parents[2]
    rules: Dict[str, Dict[str, Clause]] = {}
    for path in sorted((base / ".agents" / "rules").glob("*.md")):
        rules[path.stem] = parse_rule_file(path.stem, read_text(path))
    return rules


def clause_number_key(number: str) -> Tuple[int, ...]:
    return tuple(int(part) for part in number.split("."))


def print_clause_catalog(catalog: Dict[str, Dict[str, Clause]]) -> None:
    order = ["代码规范", "项目规范", "测试规范", "验收规范", "需求分析规范", "领域驱动设计规范"]
    names = [name for name in order if name in catalog] + sorted(set(catalog) - set(order))
    for rule in names:
        for number, clause in sorted(catalog[rule].items(), key=lambda item: clause_number_key(item[0])):
            if not clause.citable:
                continue
            title = clause.title if len(clause.title) <= 120 else clause.title[:117] + "..."
            print(f"{rule} §{number} {title}")


def parse_clause_refs(
    text: str, catalog: Dict[str, Dict[str, Clause]]
) -> Tuple[List[Tuple[str, str]], List[str]]:
    normalized = text.replace("`", "").strip()
    if not normalized:
        return [], []
    rule_pattern = "|".join(re.escape(rule) for rule in sorted(catalog, key=len, reverse=True))
    match = re.match(
        rf"^\s*(?:[-*]\s+)?《?(?P<rule>{rule_pattern})》?(?P<tail>.*)$",
        normalized,
    )
    if not match:
        if "§" in normalized:
            return [], [f"规范条款条目格式应为 规则名 §编号: {normalized}"]
        return [], []
    rule = match.group("rule")
    tail = match.group("tail")
    numbers = re.findall(r"§\s*(\d+(?:\.\d+)+)", tail)
    if not numbers:
        return [], [f"规则 {rule} 的条款条目缺少 §编号: {normalized}"]

    errors: List[str] = []
    if re.search(rf"《?(?:{rule_pattern})》?\s*§", tail):
        errors.append(f"每个规范条款条目只能引用一个规则，请分行填写: {normalized}")
    refs: List[Tuple[str, str]] = []
    seen: set[Tuple[str, str]] = set()
    for number in numbers:
        reference = (rule, number)
        if reference in seen:
            continue
        seen.add(reference)
        clause = catalog.get(rule, {}).get(number)
        if clause is None:
            errors.append(f"未找到规范条款 {rule} §{number}: {normalized}")
        elif not clause.citable:
            children = sorted(
                (
                    name
                    for name, child in catalog[rule].items()
                    if child.citable and is_clause_descendant(name, number)
                ),
                key=clause_number_key,
            )
            hint = "；可引用 " + "、".join(f"§{name}" for name in children) if children else ""
            errors.append(
                f"规范条款 {rule} §{number} 是包含子条款的分组，必须引用叶子条款{hint}"
            )
        else:
            refs.append(reference)
    return refs, errors


def get_bound_clauses(
    clause_text: str, catalog: Dict[str, Dict[str, Clause]]
) -> Tuple[List[Tuple[str, str]], List[str]]:
    refs: List[Tuple[str, str]] = []
    errors: List[str] = []
    for line in clause_text.splitlines():
        line_refs, line_errors = parse_clause_refs(line, catalog)
        refs.extend(line_refs)
        errors.extend(line_errors)
    return list(dict.fromkeys(refs)), errors


def get_evidence_field(section: str, label: str) -> Optional[str]:
    match = re.search(
        rf"^[ \t]*-[ \t]*{re.escape(label)}[：:]\s*(.+)$",
        section,
        re.MULTILINE,
    )
    if not match:
        return None
    value = strip_comments(match.group(1)).strip().strip("`").strip()
    return value or None


def parse_evidence_rows(
    section: str, catalog: Dict[str, Dict[str, Clause]]
) -> Tuple[List[Tuple[List[Tuple[str, str]], str, str]], List[str]]:
    rows: List[Tuple[List[Tuple[str, str]], str, str]] = []
    errors: List[str] = []
    for line in section.splitlines():
        stripped = line.strip()
        if not stripped.startswith("|"):
            continue
        cells = [cell.strip() for cell in stripped.strip("|").split("|")]
        if len(cells) < 3:
            continue
        if re.fullmatch(r":?-{2,}:?", cells[0]) or cells[0] in {"条款", "规则条款"}:
            continue
        refs, ref_errors = parse_clause_refs(cells[0], catalog)
        errors.extend(ref_errors)
        if refs:
            rows.append((refs, cells[1].replace("`", "").strip(), cells[2]))
    return rows, errors


def check_v3_evidence(
    task_id: str,
    block: str,
    bound: Sequence[Tuple[str, str]],
    catalog: Dict[str, Dict[str, Clause]],
    failures: List[str],
    require_tree_candidate: bool = False,
) -> None:
    if "**行为证据**" not in block or "**规范证据**" not in block:
        failures.append(f"Task {task_id} (v3) must contain **行为证据** and **规范证据**.")
        return
    section_match = NORM_EVIDENCE_RE.search(block)
    if not section_match:
        failures.append(f"Task {task_id} (v3) is missing its 规范证据 section.")
        return
    section = strip_comments(section_match.group(1))
    fields: Dict[str, Optional[str]] = {}
    for label in ("实现者", "复核者", "复核候选"):
        fields[label] = get_evidence_field(section, label)
        if fields[label] is None:
            failures.append(f"Task {task_id} (v3) 规范证据 must record {label}.")

    rows, row_errors = parse_evidence_rows(section, catalog)
    for message in row_errors:
        failures.append(f"Task {task_id} 规范证据: {message}")
    checked = bool(re.search(r"^\s*- \[x\]", block, re.MULTILINE))
    if checked:
        for label, value in fields.items():
            if value is None or re.search(r"[<>]", value):
                failures.append(f"Task {task_id} is checked but its {label} is empty or a placeholder.")
        if fields["实现者"] and fields["复核者"] and fields["实现者"].casefold() == fields["复核者"].casefold():
            failures.append(f"Task {task_id} checked evidence must name distinct implementer and reviewer.")
        candidate = fields["复核候选"]
        if require_tree_candidate and candidate and not TREE_CANDIDATE_RE.fullmatch(candidate):
            failures.append(
                f"Task {task_id} checked evidence 复核候选 must be a complete Git tree ID "
                f"written as tree:<40或64位小写十六进制>, got {candidate!r}."
            )

    covered: Dict[Tuple[str, str], Tuple[str, str]] = {}
    for refs, verdict, evidence in rows:
        for ref in refs:
            covered[ref] = (verdict, evidence)
    for ref in bound:
        label = f"{ref[0]} §{ref[1]}"
        if ref not in covered:
            failures.append(f"Task {task_id} 规范证据表 is missing a row for {label}.")
            continue
        if checked:
            verdict, evidence = covered[ref]
            if not re.match(r"^通过(?:$|[\s（(：:；;，,])", verdict):
                failures.append(f"Task {task_id} checked evidence for {label} must be 通过, got {verdict!r}.")
            if not evidence or re.search(r"[<>]", evidence):
                failures.append(f"Task {task_id} checked evidence for {label} is empty or a placeholder.")


def table_rows(block: str) -> List[str]:
    return [line for line in block.strip().splitlines() if line.strip().startswith("|")]


def strip_comments(text: str) -> str:
    return re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)


def verification_points_to_acceptance(body: str) -> bool:
    return bool(ACCEPTANCE_DIRECTIVE_RE.search(body))


def full_scope_command_reason(command: str) -> Optional[str]:
    if FULL_GATE_SCRIPT_RE.search(command):
        return "全量门禁脚本"
    if GO_FULL_CHECK_RE.search(command) and FULL_GO_SCOPE_RE.search(command):
        return "Go 全量检查"
    return None


def get_change_type(directory: Path) -> str:
    metadata_path = directory / ".openspec.yaml"
    if not metadata_path.is_file():
        return ""
    assignments = 0
    found: List[str] = []
    for raw_line in read_text(metadata_path).splitlines():
        # OpenSpec 的变更元数据是顶层 YAML；只接受不被缩进的顶层键。
        if not raw_line or raw_line != raw_line.lstrip() or raw_line.startswith("#"):
            continue
        key, separator, raw_value = raw_line.partition(":")
        if not separator or key.strip() != CHANGE_TYPE_METADATA_KEY:
            continue
        assignments += 1
        value = raw_value.split("#", 1)[0].strip().strip("'\"")
        if value:
            found.append(value)
    if assignments == 1 and len(found) == 1 and found[0] in CHANGE_TYPES:
        return found[0]
    return ""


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


OWNERSHIP_CAPABILITY_ATTRS = {"业务能力", "运行时机制", "共享技术能力"}
FRAMEWORK_OWNERSHIP_ROLES = {"运行时能力域", "框架通用契约", "生命周期契约"}
SHARED_OWNERSHIP_ROLES = {"共享能力", "跨模块契约", "独立基础库"}
OWNERSHIP_REQUIRED_ROLES = FRAMEWORK_OWNERSHIP_ROLES | SHARED_OWNERSHIP_ROLES
BUSINESS_FIRST_CLAUSES = {("项目规范", "3.4.9"), ("项目规范", "3.7.14")}
ROLE_BOUNDARY_CLAUSES = {
    ("项目规范", "3.4.10"),
    ("项目规范", "3.7.14"),
    ("项目规范", "3.7.15"),
    ("项目规范", "3.7.16"),
    ("项目规范", "3.7.17"),
}
GENERIC_OWNERSHIP_WORDS = {
    "通用",
    "公共",
    "平台底座",
    "安全底座",
    "通用能力",
    "通用组件",
    "公共能力",
    "所有模块",
    "所有业务模块",
    "全部模块",
    "多个模块",
    "平台能力",
    "安全能力",
}
OWNERSHIP_HEADERS = [
    "能力/需求",
    "能力属性",
    "权威状态与存储载体",
    "不变量与规则",
    "业务用例/生命周期",
    "主要消费方",
    "判定角色",
    "判定路径",
    "依据",
    "复核",
]


def normalize_short_cell(text: str) -> str:
    return re.sub(r"[\s`'\"。；;，,：:（）()]+", "", text).casefold()


def is_none_marker(text: str) -> bool:
    value = re.sub(r"[。.\s`]+", "", text).casefold()
    return value in {"", "-", "无", "不适用", "暂无", "none", "n/a"}


def is_generic_ownership_text(text: str) -> bool:
    value = normalize_short_cell(text)
    if not value:
        return False
    if value in {normalize_short_cell(word) for word in GENERIC_OWNERSHIP_WORDS}:
        return True
    if re.match(r"^(?:所有|全部|多个|各个|各)(?:业务)?模块", value):
        return True
    return bool(
        re.fullmatch(
            r"(?:所有|全部|多个|各个|各)?(?:业务)?模块"
            r"(?:都|均|会|要|需要|需|要求|共同|一起|共|各自|必须|全部|全都|得|应|须|皆)*"
            r"(?:用|使用|需要|依赖|共用|共享|调用|被调用|使用到|用到)?",
            value,
        )
    )


def path_is_covered_by(path: str, owned_paths: Sequence[str]) -> bool:
    candidate = path.rstrip("/")
    for owned in owned_paths:
        root = owned.rstrip("/")
        if candidate == root or candidate.startswith(root + "/"):
            return True
    return False


OWNERSHIP_REF_ID_RE = re.compile(r"(?<![A-Za-z0-9_-])(?:R|BR|AC)-\d+(?![A-Za-z0-9_-])")


def has_positive_ownership_reference(
    attribution_basis: str, required_ids: set[str]
) -> bool:
    for match in re.finditer(r"能力归属判定[：:]\s*", attribution_basis):
        prefix = re.sub(r"[\s；;，,。.、：:]+$", "", attribution_basis[: match.start()])
        if re.search(r"(?:不引用|未引用|拒绝|否定|不|未|无|非|待|否)\s*$", prefix):
            continue
        rest = attribution_basis[match.end() :].strip()
        parsed = re.match(r"^([^；;\n]+?)\s*[；;]\s*(.+)$", rest)
        if not parsed:
            continue
        id_part = parsed.group(1).strip()
        reference = parsed.group(2).strip()
        ids = set(OWNERSHIP_REF_ID_RE.findall(id_part))
        residue = OWNERSHIP_REF_ID_RE.sub("", id_part)
        if re.sub(r"[、,，/\s]+", "", residue) or not ids:
            continue
        if required_ids and not (ids & required_ids):
            continue
        if not reference or is_none_marker(reference):
            continue
        if re.match(r"^(?:待|未|不|无|非|否|拒绝|否定)", reference):
            continue
        if re.search(
            r"(?:^|[（(，,；;、\s])(?:否|否定|拒绝|不成立|不引用|未引用|待定|未定|未通过)",
            reference,
        ):
            continue
        return True
    return False


def test_capability_ownership(
    design: str, change_type: str, skeleton: Sequence[Entry], failures: List[str]
) -> None:
    if change_type != "code":
        return
    blocks = CAPABILITY_OWNERSHIP_RE.findall(design)
    if len(blocks) != 1:
        failures.append("Code design must contain exactly one bounded capability-ownership block.")
        return
    rows = table_rows(blocks[0])
    if len(rows) < 3:
        failures.append("capability-ownership needs a header, a separator and at least one row.")
        return
    header_cells = [cell.strip() for cell in rows[0].strip().strip("|").split("|")]
    if header_cells != OWNERSHIP_HEADERS:
        failures.append(
            "capability-ownership header must declare exactly: " + " | ".join(OWNERSHIP_HEADERS)
        )
        return
    columns = len(OWNERSHIP_HEADERS)
    separator_cells = [cell.strip() for cell in rows[1].strip().strip("|").split("|")]
    if len(separator_cells) != columns or not all(
        re.fullmatch(r":?-{3,}:?", cell) for cell in separator_cells
    ):
        failures.append("capability-ownership separator does not match the header columns.")
        return

    known_roles = {entry.role.casefold(): entry.role for entry in skeleton}
    owned_paths: List[str] = []
    owned_records: List[Tuple[set[str], List[str]]] = []
    for row in rows[2:]:
        cells = row.strip().strip("|").split("|")
        if len(cells) != columns:
            failures.append(f"Malformed capability-ownership row (expected {columns} columns): {row}")
            continue
        cells = [cell.strip() for cell in cells]
        if any(not cell for cell in cells):
            failures.append(f"capability-ownership row is missing a required cell: {row}")
            continue
        if re.search(r"[<>]", row):
            failures.append(f"capability-ownership row still contains a placeholder: {row}")
            continue

        requirement = cells[0].strip("`")
        if not ID_RE.search(requirement):
            failures.append(
                f"capability-ownership row '{requirement}' must reference a baseline R/BR/AC ID."
            )
            continue
        attribute = cells[1].strip("`")
        state = cells[2]
        rules = cells[3]
        use_case = cells[4]
        consumer = cells[5]
        role_raw = cells[6].strip("`")
        path_cell = cells[7]
        basis = cells[8]

        if attribute not in OWNERSHIP_CAPABILITY_ATTRS:
            failures.append(
                f"capability-ownership '{requirement}' has invalid 能力属性 {attribute!r}; "
                "use 业务能力, 运行时机制 or 共享技术能力."
            )
            continue
        if is_generic_ownership_text(consumer):
            failures.append(
                f"capability-ownership '{requirement}' 主要消费方 must name concrete packages, "
                "roles or protocol callers instead of a generic word."
            )
        if is_generic_ownership_text(basis):
            failures.append(
                f"capability-ownership '{requirement}' 依据 must explain the capability nature "
                "instead of a generic word."
            )
        role_key = re.split(r"[（(]", role_raw, maxsplit=1)[0].strip().strip("`")
        raw_paths = [raw.strip() for raw in CODESPAN_RE.findall(path_cell)]
        if not raw_paths or any(is_none_marker(raw) for raw in raw_paths):
            failures.append(f"capability-ownership '{requirement}' must name a concrete 判定路径.")
            continue

        if attribute == "业务能力":
            if role_key in known_roles and role_key.casefold() != "业务模块".casefold():
                failures.append(
                    f"capability-ownership '{requirement}' is 业务能力 and must belong to 业务模块, "
                    f"not '{role_key}'."
                )
            if all(is_none_marker(value) for value in (state, rules, use_case)):
                failures.append(
                    f"capability-ownership '{requirement}' is 业务能力 but declares no authoritative "
                    "state, rule or use case."
                )
        else:
            if role_key not in known_roles:
                failures.append(
                    f"capability-ownership '{requirement}' role '{role_key}' is not a skeleton role."
                )
            elif attribute == "运行时机制" and role_key not in FRAMEWORK_OWNERSHIP_ROLES:
                failures.append(
                    f"capability-ownership '{requirement}' 运行时机制 requires a framework role, "
                    f"not '{role_key}'."
                )
            elif attribute == "共享技术能力" and role_key not in SHARED_OWNERSHIP_ROLES:
                failures.append(
                    f"capability-ownership '{requirement}' 共享技术能力 requires a shared role, "
                    f"not '{role_key}'."
                )
            state_declared = is_none_marker(state) or state.strip().strip("`") == "机制运行态"
            rule_declared = is_none_marker(rules) or rules.strip().strip("`") == "机制规则"
            use_case_declared = (
                is_none_marker(use_case) or use_case.strip().strip("`") == "机制生命周期"
            )
            if not (state_declared and rule_declared and use_case_declared):
                failures.append(
                    f"capability-ownership '{requirement}' is {attribute} and must declare "
                    "closed non-business markers (机制运行态/机制规则/机制生命周期 or 无)."
                )

        row_owned_paths: List[str] = []
        for relative in raw_paths:
            if relative == "-":
                continue
            if not PATH_RE.fullmatch(relative) or ".." in relative.split("/"):
                failures.append(
                    f"capability-ownership '{requirement}' has invalid 判定路径: {relative!r}"
                )
                continue
            entry = resolve_path_entry(relative, skeleton)
            if entry is None:
                failures.append(
                    f"capability-ownership '{requirement}' path belongs to no skeleton role: {relative}"
                )
                continue
            owned_paths.append(relative)
            row_owned_paths.append(relative)
            if attribute == "业务能力":
                if entry.role.casefold() != "业务模块".casefold():
                    failures.append(
                        f"capability-ownership '{requirement}' is 业务能力 but path '{relative}' "
                        f"belongs to '{entry.role}', not 业务模块."
                    )
                else:
                    module = business_module_for_path(relative)
                    if role_key not in known_roles and module and role_key.casefold() != module.casefold():
                        failures.append(
                            f"capability-ownership '{requirement}' role '{role_key}' does not match "
                            f"path module '{module}': {relative}"
                        )
            elif entry.role.casefold() != role_key.casefold():
                failures.append(
                    f"capability-ownership '{requirement}' path '{relative}' belongs to "
                    f"'{entry.role}', not '{role_key}'."
                )
        if row_owned_paths:
            owned_records.append((set(ID_RE.findall(requirement)), row_owned_paths))

    for block in PLACEMENT_RE.findall(design):
        for row in table_rows(strip_comments(block))[2:]:
            cells = row.strip().strip("|").split("|")
            if len(cells) < 5 or cells[1].strip("`") == "-":
                continue
            for raw in CODESPAN_RE.findall(cells[2]):
                relative = raw.strip()
                if relative in {"", "-"}:
                    continue
                entry = resolve_path_entry(relative, skeleton)
                if (
                    entry is not None
                    and entry.role in OWNERSHIP_REQUIRED_ROLES
                    and not path_is_covered_by(relative, owned_paths)
                ):
                    failures.append(
                        f"Placement path '{relative}' belongs to '{entry.role}' and must be covered "
                        "by capability-ownership 判定路径."
                    )

    for block in ATTRIBUTION_RE.findall(design):
        for row in table_rows(strip_comments(block))[2:]:
            cells = row.strip().strip("|").split("|")
            if len(cells) < 6:
                continue
            monitored: List[str] = []
            required_ids: set[str] = set()
            for raw in CODESPAN_RE.findall(cells[2]):
                relative = raw.strip()
                if relative in {"", "-"}:
                    continue
                entry = resolve_path_entry(relative, skeleton)
                if entry is None or entry.role not in OWNERSHIP_REQUIRED_ROLES:
                    continue
                monitored.append(relative)
                for ids, paths in owned_records:
                    if path_is_covered_by(relative, paths):
                        required_ids.update(ids)
                if not path_is_covered_by(relative, owned_paths):
                    failures.append(
                        f"Module attribution path '{relative}' belongs to '{entry.role}' and must "
                        "be covered by capability-ownership 判定路径."
                    )
            if monitored and not has_positive_ownership_reference(cells[3], required_ids):
                failures.append(
                    f"Module attribution path '{monitored[0]}' must reference its capability "
                    "ownership decision in 裁决依据 as 能力归属判定：<对应编号>；<具体依据>, "
                    "not pending, empty, negated or mismatched."
                )


def test_design_review(design: str, change_type: str, failures: List[str]) -> None:
    if change_type != "code":
        return
    blocks = DESIGN_REVIEW_RE.findall(design)
    if len(blocks) != 1:
        failures.append("Code design must contain exactly one bounded design-review block.")
        return
    block = strip_comments(blocks[0])
    fields: Dict[str, Optional[str]] = {}
    for label in ("设计作者", "独立复核者", "复核结论", "复核依据"):
        fields[label] = get_evidence_field(block, label)
        if fields[label] is None:
            failures.append(f"design-review must record {label}.")
        elif re.search(r"[<>]", fields[label] or ""):
            failures.append(f"design-review {label} still contains a placeholder.")
    author = fields["设计作者"]
    reviewer = fields["独立复核者"]
    if author and reviewer and author.casefold() == reviewer.casefold():
        failures.append("design-review author and independent reviewer must be different.")
    conclusion = fields["复核结论"]
    if conclusion and not re.match(r"^通过(?:$|[\s（(：:；;，,])", conclusion):
        failures.append(f"design-review 复核结论 must be 通过, got {conclusion!r}.")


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
        if not re.fullmatch(r"[\w.-]+", module) or module in {".", "..", "-"} or not paths:
            failures.append(f"ddd-scope row must name a module directory and a code-formatted path: {row}")
            continue
        for raw in paths:
            relative = raw.strip()
            parts = relative.rstrip("/").split("/")
            if relative == "-" or not PATH_RE.fullmatch(relative) or ".." in parts:
                failures.append(f"Expected a concrete repository-relative path in ddd-scope: {relative!r}")
                continue
            if parts[:3] != ["internal", "module", module]:
                failures.append(f"ddd-scope path must be under the declared module internal/module/{module}/: {relative}")
                continue
            entry = resolve_path_entry(relative, skeleton)
            if entry is None:
                failures.append(f"ddd-scope path does not belong to any skeleton role: {relative}")
            elif entry.role.casefold() != "业务模块".casefold():
                failures.append(f"ddd-scope path must belong to a business module: {relative}")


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


def business_module_for_path(relative: str) -> Optional[str]:
    parts = relative.rstrip("/").split("/")
    if (
        len(parts) < 3
        or parts[:2] != ["internal", "module"]
        or parts[2] in {".", "-"}
        or ".." in parts
        or not PATH_RE.fullmatch(relative)
    ):
        return None
    return parts[2]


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

    rows = table_rows(strip_comments(blocks[0]))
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
    affected = get_record(design, "affected-modules").strip()
    affected_names: set[str] = set()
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
            if not name:
                continue
            name_key = name.casefold()
            affected_names.add(name_key)
            if not re.search(
                r"(?<![\w])" + re.escape(name_key) + r"(?![\w])",
                name_haystack,
            ):
                failures.append(f"affected module is missing from module-attribution: {name}")

    missing_modules: dict[str, tuple[str, str]] = {}
    for block in PLACEMENT_RE.findall(design) + blocks:
        for row in table_rows(strip_comments(block))[2:]:
            cells = row.strip().strip("|").split("|")
            if len(cells) < 3:
                continue
            for raw in CODESPAN_RE.findall(cells[2]):
                relative = raw.strip()
                module = business_module_for_path(relative)
                if module is not None and module.casefold() not in affected_names:
                    missing_modules.setdefault(module.casefold(), (module, relative))
    for module, relative in missing_modules.values():
        failures.append(f"affected-modules omits business module {module}: {relative}")

    attributed_ids: set[str] = set()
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
        attributed_ids.update(ID_RE.findall(requirement))

        role_key = re.split(r"[（(]", role_raw, maxsplit=1)[0].strip().strip("`").strip()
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
            elif entry.role.casefold() == "业务模块".casefold():
                path_module = business_module_for_path(relative)
                if path_module is None:
                    failures.append(f"Module-attribution path must identify a business module directory: {relative}")
                elif role_key.casefold() != path_module.casefold():
                    failures.append(
                        f"Module-attribution row '{requirement}' names business module '{role_key}', "
                        f"but path belongs to '{path_module}': {relative}"
                    )

    if change_type == "code":
        baseline_ids = sorted(set(RULE_ID_RE.findall(baseline)) | set(in_scope_ids(baseline)))
        missing = [item for item in baseline_ids if item not in attributed_ids]
        if missing:
            failures.append("module-attribution does not cover baseline IDs: " + ", ".join(missing))
        if affected.casefold() in {"无", "-", "none"} and not has_platform_only_placement(
            design, skeleton
        ):
            failures.append(
                "x-change-type: code with affected-modules 无 requires a platform-only placement table: "
                "at least one real path, no internal/module/ path, and no protobuf/ or internal/contract/ path."
            )


def is_explicit_directory_path(relative: str) -> bool:
    return (
        relative.endswith(("/", "/."))
        or relative == "internal/module"
        or (relative.startswith("internal/module/") and relative.count("/") == 2)
    )


def test_task_file_placement(
    paths_by_task: Dict[str, List[str]], design: str, failures: List[str]
) -> None:
    placement_paths: set[str] = set()
    attribution_paths: set[str] = set()
    for table, paths_in_table in ((PLACEMENT_RE, placement_paths), (ATTRIBUTION_RE, attribution_paths)):
        for block in table.findall(design):
            for row in table_rows(strip_comments(block))[2:]:
                cells = [cell.strip() for cell in row.strip().strip("|").split("|")]
                if len(cells) < 5 or cells[1].strip("`") == "-":
                    continue
                if cells[4].strip("`") in {"", "-", "无", "无变更", "无代码变更", "只读"}:
                    continue
                for raw in CODESPAN_RE.findall(cells[2]):
                    relative = raw.strip()
                    if relative != "-" and PATH_RE.fullmatch(relative) and ".." not in relative.split("/"):
                        paths_in_table.add(relative)

    design_paths = placement_paths | attribution_paths
    task_write_paths: set[str] = set()
    for task_id, paths in paths_by_task.items():
        for relative in paths:
            in_module = relative == "internal/module" or relative.startswith("internal/module/")
            if in_module and is_explicit_directory_path(relative):
                failures.append(
                    f"Task {task_id} Files must name a file within the business module: {relative!r}"
                )
                continue
            task_write_paths.add(relative)
            eligible_paths = placement_paths if in_module else design_paths
            if relative not in eligible_paths:
                message = f"Task {task_id} Files path has no matching write entry in design.md: {relative!r}"
                if in_module:
                    message += " (list the file as a write in the placement table)"
                failures.append(message)

    for relative in sorted(placement_paths - task_write_paths):
        if not is_explicit_directory_path(relative):
            failures.append(f"Placement file is missing from task Files write entries: {relative}")


def test_task_boundary_bindings(
    paths_by_task: Dict[str, List[str]],
    skeleton: Sequence[Entry],
    bound_by_task: Dict[str, List[Tuple[str, str]]],
    failures: List[str],
) -> None:
    if not skeleton:
        return
    for task_id, paths in paths_by_task.items():
        roles: set[str] = set()
        for path in paths:
            entry = resolve_path_entry(path, skeleton)
            if entry is not None and entry.role in OWNERSHIP_REQUIRED_ROLES:
                roles.add(entry.role)
        if not roles:
            continue
        refs = set(bound_by_task.get(task_id, []))
        if not refs & BUSINESS_FIRST_CLAUSES:
            failures.append(
                f"Task {task_id} writes framework/shared paths but its 规范条款 must bind "
                "项目规范 §3.4.9 or §3.7.14 (business-module-first ownership)."
            )
        if not refs & ROLE_BOUNDARY_CLAUSES:
            failures.append(
                f"Task {task_id} writes framework/shared paths but its 规范条款 must bind a "
                "role-boundary clause (项目规范 §3.4.10 or §3.7.14-§3.7.17)."
            )
        if "框架通用契约" in roles and ("项目规范", "3.7.16") not in refs:
            failures.append(
                f"Task {task_id} writes framework/packet paths and must bind 项目规范 §3.7.16 "
                "(cross-layer protocol admission)."
            )


def test_plan_format(
    directory: Path,
    failures: List[str],
    warnings: List[str],
    skeleton: Optional[Sequence[Entry]] = None,
    change_type: Optional[str] = None,
) -> None:
    tasks_path = directory / "tasks.md"
    if not tasks_path.is_file():
        return
    text = read_text(tasks_path)

    plan_format = PLAN_FORMAT_RE.search(text)
    if not plan_format:
        warnings.append(
            "tasks.md uses legacy format; new changes must include <!-- plan-format: v3 --> and ### Task sections."
        )
        return
    plan_version = plan_format.group(1)
    tree_candidate_policy = bool(TREE_CANDIDATE_POLICY_RE.search(text))
    if plan_version == "v2":
        warnings.append(
            "tasks.md uses legacy plan-format v2; new changes must use v3 with leaf-clause binding and clause-level evidence."
        )
    catalog = load_rule_clauses() if plan_version == "v3" else {}

    if change_type is None:
        change_type = get_change_type(directory)
        if not change_type:
            failures.append(CHANGE_TYPE_METADATA_ERROR)
    if not change_type:
        change_type = "code"

    if not re.search(r"^## 验证[ \t]*\r?$", text, re.MULTILINE):
        failures.append('tasks.md must contain a "## 验证" section.')
    else:
        verify = VERIFY_RE.search(text)
        body = strip_comments(verify.group(1)).strip() if verify else ""
        if change_type == "code":
            if not verification_points_to_acceptance(body):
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

    tasks = list(iter_task_blocks(text))
    if not tasks:
        failures.append('tasks.md must contain at least one "### Task <id>: <name>" section.')
        return
    task_ids: set[str] = set()
    duplicate_ids: set[str] = set()
    for task in tasks:
        if task.task_id in task_ids:
            duplicate_ids.add(task.task_id)
        task_ids.add(task.task_id)
    if duplicate_ids:
        failures.append("tasks.md contains duplicate Task IDs: " + ", ".join(sorted(duplicate_ids)))
        return
    if plan_version == "v2" and any(
        re.search(r"^\s*- \[ \]", task.body, re.MULTILINE) for task in tasks
    ):
        failures.append(
            "tasks.md uses legacy plan-format v2 with incomplete tasks; new changes must use plan-format v3."
        )
    all_tasks_checked = all(
        not re.search(r"^\s*- \[ \]", task.body, re.MULTILINE)
        and bool(re.search(r"^\s*- \[x\]", task.body, re.MULTILINE))
        for task in tasks
    )
    enforce_tree_candidate = tree_candidate_policy
    if plan_version == "v3" and not tree_candidate_policy:
        if all_tasks_checked:
            warnings.append(
                "tasks.md is a completed legacy v3 plan without sdd-candidate-format: tree; "
                "new changes must record reviewed candidates as tree:<sha>."
            )
        else:
            failures.append(
                "tasks.md must include <!-- sdd-candidate-format: tree -->; "
                "only completed legacy v3 plans may omit it."
            )
            enforce_tree_candidate = True

    bound_by_task: Dict[str, List[Tuple[str, str]]] = {}
    paths_by_task: Dict[str, List[str]] = {}
    allow_legacy_unquoted_paths = all_tasks_checked and (plan_version == "v2" or not tree_candidate_policy)
    for task in tasks:
        task_id = task.task_id
        block = task.body
        bound: List[Tuple[str, str]] = []
        try:
            paths_by_task[task_id] = parse_files(task, allow_legacy_unquoted_paths=allow_legacy_unquoted_paths).paths
        except TaskFilesError as exc:
            failures.append(f"Task {task_id} Files 声明无效:\n{exc}")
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
        step3 = STEP3_RE.search(block)
        if not step3:
            failures.append(f"Task {task_id} must contain Step 3 as a checklist item with a review section.")
        elif "非实现者" not in step3.group(1) or "复核" not in step3.group(1):
            failures.append(f"Task {task_id} Step 3 must require independent non-implementer review.")
        clauses = CLAUSES_RE.search(block)
        if not clauses:
            failures.append(f"Task {task_id} is missing **规范条款：**.")
        else:
            clause_text = strip_comments(clauses.group(1))
            if re.search(r"[<>]", clause_text):
                failures.append(f"Task {task_id} 规范条款 still contains placeholders.")
            if plan_version == "v3":
                bound, clause_errors = get_bound_clauses(clause_text, catalog)
                for message in clause_errors:
                    failures.append(f"Task {task_id}: {message}")
                if change_type == "code" and not bound:
                    failures.append(
                        f"Task {task_id} 规范条款 must cite at least one citable leaf clause; use --list-clauses."
                    )
                if change_type in {"governance", "docs"} and not bound and not re.search(
                    r"不适用|无", clause_text
                ):
                    failures.append(
                        f"Task {task_id} 规范条款 must cite citable leaf clauses or state 不适用 for governance/docs changes."
                    )
            else:
                if change_type == "code" and not CLAUSE_REF_RE.search(clause_text):
                    failures.append(
                        f"Task {task_id} 规范条款 must cite at least one rule clause such as 代码规范 §6.2."
                    )
                if change_type in {"governance", "docs"} and not (
                    CLAUSE_REF_RE.search(clause_text) or re.search(r"不适用|无", clause_text)
                ):
                    failures.append(
                        f"Task {task_id} 规范条款 must cite applicable clauses or state 不适用 for governance/docs changes."
                    )

        runs = RUN_COMMAND_RE.findall(strip_comments(block))
        if not runs:
            failures.append(f"Task {task_id} has no executable Run: command.")
        else:
            concrete = False
            for command in runs:
                command = command.strip()
                if command and not re.search(r"[<>]", command):
                    concrete = True
                    reason = full_scope_command_reason(command)
                    if reason:
                        failures.append(
                            f"Task {task_id} Run: must be task-scoped; "
                            f"full-suite verification ({reason}) belongs to VERIFICATION/CI: {command!r}"
                        )
            if not concrete:
                failures.append(f"Task {task_id} Run: command is still a placeholder.")

        if not re.search(r"^\s*Expected:\s*\S", block, re.MULTILINE):
            failures.append(f"Task {task_id} has no Expected: line.")
        if not re.search(r"^\s*git commit\b", task.text, re.MULTILINE):
            failures.append(f"Task {task_id} has no git commit step.")

        if re.search(r"^\s*- \[x\]", block, re.MULTILINE):
            if "行为证据" not in block or "规范证据" not in block:
                failures.append(f"Task {task_id} is checked but lacks behavior/spec evidence.")
            if re.search(r"[<>]", block):
                failures.append(f"Task {task_id} is checked but still contains placeholders like <...>.")
            if not re.search(r"复核[者人]\s*[：:]", block):
                failures.append(f"Task {task_id} is checked but lacks a named reviewer in 规范证据.")
        if plan_version == "v3":
            check_v3_evidence(task_id, block, bound, catalog, failures, enforce_tree_candidate)
            bound_by_task[task_id] = list(bound)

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
        design = read_text(design_path) if design_path.is_file() else ""
        test_task_file_placement(paths_by_task, design, failures)
        if plan_version == "v3":
            if skeleton is None:
                skeleton = test_skeleton(Path(__file__).resolve().parents[2], [])
            test_task_boundary_bindings(paths_by_task, skeleton, bound_by_task, failures)


def test_acceptance_report(directory: Path, failures: List[str]) -> None:
    acceptance_path = directory / "acceptance.md"
    if not acceptance_path.is_file():
        failures.append("Acceptance evidence requires acceptance.md in the change directory.")
        return
    acceptance = read_text(acceptance_path)
    conclusion = re.search(r"整体结论[：:]\s*(.+)", acceptance)
    if not conclusion or not strip_comments(conclusion.group(1)).strip():
        failures.append("acceptance.md must record a non-empty 整体结论.")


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
        if require_acceptance:
            failures.append("baseline must record run-mode.")
        else:
            warnings.append("baseline has no run-mode.")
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
    if mode != "autonomous" and acceptance_path.is_file():
        acceptance_mode = get_record(read_text(acceptance_path), "acceptance-mode")
        if not acceptance_mode:
            if change_type == "code" and require_acceptance:
                failures.append("acceptance.md must record acceptance-mode for code changes.")
            else:
                warnings.append("acceptance.md has no acceptance-mode; treated as legacy.")
        elif acceptance_mode != mode:
            failures.append(f"acceptance-mode {acceptance_mode} does not match run-mode {mode}.")


def test_change_artifacts(
    root: Path,
    directory: Path,
    skeleton: Sequence[Entry],
    require_acceptance: bool,
    failures: List[str],
    warnings: List[str],
) -> None:
    baseline_path = directory / "01-requirements-baseline.md"
    annex_path = directory / "02-ddd-architecture.md"
    design_path = directory / "design.md"
    check_annex = annex_path.is_file()
    change_type = get_change_type(directory)

    if not change_type:
        failures.append(CHANGE_TYPE_METADATA_ERROR)
    elif change_type == "code" and not design_path.is_file():
        failures.append(
            "Code change requires design.md with capability-ownership and design-review "
            "before tasks.md can be generated."
        )

    if design_path.is_file():
        design = read_text(design_path)
        statuses = re.findall(r"<!--[ \t]*ddd-status:[ \t]*([^<>\r\n]*?)[ \t]*-->", design)
        if len(statuses) != 1 or statuses[0] not in {"enabled", "disabled"}:
            failures.append("Design must declare exactly one DDD status: enabled or disabled.")
        elif statuses[0] == "enabled" and not check_annex:
            failures.append("Design with ddd-status: enabled requires 02-ddd-architecture.md.")
        elif statuses[0] == "disabled":
            check_annex = False
        test_placement(design, skeleton, failures)
        test_capability_ownership(design, change_type, skeleton, failures)
        test_design_review(design, change_type, failures)
        baseline = read_text(baseline_path) if baseline_path.is_file() else ""
        test_attribution(design, baseline, skeleton, change_type, failures)

    if check_annex:
        annex = read_text(annex_path)
        test_ddd_scope(annex, skeleton, failures)
        for section in ("domain", "ports", "transaction", "impact"):
            if not re.search(
                r"^<!-- ddd-annex: " + re.escape(section) + r" -->[ \t]*\r?$",
                annex,
                re.MULTILINE,
            ):
                failures.append(f"DDD annex section missing: {section}")

    test_plan_format(directory, failures, warnings, skeleton, change_type=change_type)
    if require_acceptance:
        tasks_path = directory / "tasks.md"
        tasks_text = read_text(tasks_path) if tasks_path.is_file() else ""
        verify = VERIFY_RE.search(tasks_text)
        verify_body = strip_comments(verify.group(1)).strip() if verify else ""
        needs_report = change_type == "code" or verification_points_to_acceptance(verify_body)
        if needs_report or (directory / "acceptance.md").is_file():
            test_acceptance_report(directory, failures)
    test_run_mode(root, directory, failures, warnings, require_acceptance)


def selftest_plan(
    plan_version: str,
    clauses: Sequence[str],
    rows: Sequence[Tuple[str, str, str]],
    checked: bool,
    implementer: str = "implementation-agent",
    reviewer: str = "compliance-reviewer",
    candidate: str = "tree:" + "a" * 40,
    files: str = "- Test: 无",
) -> str:
    box = "x" if checked else " "
    clause_lines = "\n".join(f"- {clause}" for clause in clauses)
    row_lines = "\n".join(f"  | {clause} | {verdict} | {evidence} |" for clause, verdict, evidence in rows)
    return f"""<!-- plan-format: {plan_version} -->
<!-- sdd-candidate-format: tree -->

## Review Focus
- 空名称应在创建客户端前被拒绝（Task 1.1 覆盖）

### Task 1.1: 示例校验

**Files:**
{files}

**规范条款：**
{clause_lines}

**Interfaces:**
- Consumes: 无
- Produces: 无

- [{box}] **Step 0: 写前读规（IMPLEMENTATION / 治理）**
  - 按 IMPLEMENTATION 读取《项目规范》《代码规范》。
- [{box}] **Step 1: 实现**
- [{box}] **Step 2: 定向验证**
  Run: `go test ./internal/module/example -run TestExample`
  Expected: 通过
- [{box}] **Step 3: 写后检查与独立规范复核**
  - 主执行者派发非实现者审查者，对照条款逐条复核。
- [{box}] **Step 4: 提交**
  ```sh
  git add file.go
  git commit -m "示例"
  ```
- **行为证据**：命令 `go test ./internal/module/example -run TestExample`；退出码 0；证据位置 `internal/module/example/service_test.go:10`。
- **规范证据**：
  - 实现者：`{implementer}`
  - 复核者：`{reviewer}`
  - 复核候选：`{candidate}`
  | 条款 | 结论 | 证据 |
  | --- | --- | --- |
{row_lines}

## 验证
验证：见 acceptance.md
"""


def selftest_attribution_design(role: str) -> str:
    return "\n".join(
        [
            "<!-- ddd-status: disabled -->",
            "<!-- affected-modules: 无 -->",
            "<!-- workflow-placement -->",
            "| 产物 | 角色 | 路径 | 规则依据 | 变更 |",
            "| --- | --- | --- | --- | --- |",
            "| 时间轮 | 独立基础库 | `pkg/timewheel/` | §3.6 | 新增 |",
            "<!-- /workflow-placement -->",
            "<!-- module-attribution -->",
            "| 需求/规则 | 业务模块/角色 | 归属路径 | 裁决依据 | 变更 | 复核 |",
            "| --- | --- | --- | --- | --- | --- |",
            f"| R-01 / BR-01 / AC-01 | {role} | `pkg/timewheel/` | 平台底座、无业务模块；§3.6 | 新增 | 待复核 |",
            "<!-- /module-attribution -->",
            "",
        ]
    )


def selftest_ownership_design(
    *,
    attribute: str = "业务能力",
    role: str = "业务模块",
    path: str = "internal/module/auth/",
    placement_path: Optional[str] = None,
    state: str = "会话记录、账号撤销代次与 refresh 摘要",
    rules: str = "空闲/绝对时限、续期轮换、重用撤销",
    use_case: str = "登录、会话校验、续期、退出、撤销",
    consumer: str = "framework/middleware 经接口调用",
    basis: str = "§3.4.9；认证会话拥有独立业务状态与规则",
    attribution_basis: Optional[str] = None,
    review: str = "已复核",
    placement_extra: str = "",
    ownership_extra: str = "",
    include_block: bool = True,
) -> str:
    shown_path = placement_path or path
    lines = [
        "<!-- ddd-status: disabled -->",
        "<!-- workflow-placement -->",
        "| 产物 | 角色 | 路径 | 规则依据 | 变更 |",
        "| --- | --- | --- | --- | --- |",
        f"| 能力示例 | {role} | `{shown_path}` | §3.4.9、§3.7.14 | 新增 |",
    ]
    if placement_extra:
        lines.append(placement_extra)
    lines.extend(
        [
            "<!-- /workflow-placement -->",
            "<!-- affected-modules: 无 -->",
            "<!-- module-attribution -->",
            "| 需求/规则 | 业务模块/角色 | 归属路径 | 裁决依据 | 变更 | 复核 |",
            "| --- | --- | --- | --- | --- | --- |",
            f"| R-01 / BR-01 / AC-01 | {role} | `{shown_path}` | {attribution_basis or f'能力归属判定：R-03；{basis}'} | 新增 | 已复核 |",
            "<!-- /module-attribution -->",
        ]
    )
    if include_block:
        lines.extend(
            [
                "<!-- capability-ownership -->",
                "| 能力/需求 | 能力属性 | 权威状态与存储载体 | 不变量与规则 | 业务用例/生命周期 | 主要消费方 | 判定角色 | 判定路径 | 依据 | 复核 |",
                "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
                f"| R-03 认证与会话 | {attribute} | {state} | {rules} | {use_case} | {consumer} | {role} | `{path}` | {basis} | {review} |",
            ]
        )
        if ownership_extra:
            lines.append(ownership_extra)
        lines.append("<!-- /capability-ownership -->")
    return "\n".join(lines) + "\n"


def selftest_design_review(
    author: str = "design-author",
    reviewer: str = "design-reviewer",
    conclusion: str = "通过",
    basis: str = "业务状态与规则归业务模块，framework 只通过接口使用结果",
) -> str:
    return "\n".join(
        [
            "<!-- design-review -->",
            f"- 设计作者：{author}",
            f"- 独立复核者：{reviewer}",
            f"- 复核结论：{conclusion}",
            f"- 复核依据：{basis}",
            "<!-- /design-review -->",
            "",
        ]
    )


def selftest_metadata(change_type: str = "code") -> str:
    return (
        "schema: openspec-ddd-enterprise\n"
        "created: 2026-12-16\n"
        f"x-change-type: {change_type}\n"
    )


def run_self_test() -> int:
    catalog = load_rule_clauses()
    failures: List[str] = []
    if not verification_points_to_acceptance("验证：见 acceptance.md"):
        failures.append("自检未识别需要验收报告的验证指令")
    if verification_points_to_acceptance("本变更为 governance，不创建 `acceptance.md`。"):
        failures.append("自检误把静态治理结论中对 acceptance.md 的否定提及当作验收指令")
    for rule, number in (("代码规范", "3.1.1"), ("代码规范", "3.1.6"), ("项目规范", "4.2")):
        clause = catalog.get(rule, {}).get(number)
        if clause is None or not clause.citable:
            failures.append(f"自检规则目录缺少可引用条款: {rule} §{number}")
    for number in ("3.4.9", "3.4.10", "3.7.14", "3.7.15", "3.7.16", "3.7.17"):
        clause = catalog.get("项目规范", {}).get(number)
        if clause is None or not clause.citable:
            failures.append(f"自检规则目录缺少能力归属叶子条款: 项目规范 §{number}")
    parent = catalog.get("代码规范", {}).get("3.1")
    if parent is None or parent.citable:
        failures.append("自检规则目录没有将 代码规范 §3.1 识别为分组")

    clauses = ["代码规范 §3.1.1（导出 API 文档）", "代码规范 §3.1.6（字段约束文档）"]
    rows = [
        ("代码规范 §3.1.1", "通过", "示例.go:10 导出说明与行为一致"),
        ("代码规范 §3.1.6", "通过", "示例.go:16 字段约束已说明"),
    ]

    def with_run(command: str) -> str:
        return selftest_plan("v3", clauses, rows, True).replace(
            "go test ./internal/module/example -run TestExample", command
        )

    plan_with_run = selftest_plan("v3", clauses, rows, True)
    run_line = "  Run: `go test ./internal/module/example -run TestExample`\n"
    plan_without_run = plan_with_run.replace(run_line, "", 1)
    duplicate_task = next(iter_task_blocks(plan_with_run)).text
    adjacent_task = duplicate_task.replace("### Task 1.1:", "### Task 1.2:", 1)

    cases = [
        ("valid v3 checked", plan_with_run, [], True),
        (
            "duplicate task id rejected",
            plan_with_run.replace("## 验证", duplicate_task + "## 验证", 1),
            ["duplicate Task IDs: 1.1"],
            False,
        ),
        (
            "literal headings in a fenced example stay in the task",
            plan_with_run.replace(
                run_line,
                "```markdown\n## Example heading\n### Task 9.9: example\n```\n" + run_line,
                1,
            ),
            [],
            True,
        ),
        (
            "fenced example Run is not a real command",
            plan_without_run.replace(
                "  Expected: 通过",
                "```markdown\n### Task 9.9: example\n" + run_line + "```\n  Expected: 通过",
                1,
            ),
            ["Task 1.1 has no executable Run: command."],
            False,
        ),
        (
            "adjacent task Run is outside the first task",
            plan_without_run.replace("## 验证", adjacent_task + "## 验证", 1),
            ["Task 1.1 has no executable Run: command."],
            False,
        ),
        (
            "next phase Run is outside the task",
            plan_without_run.replace("## 验证", "## Phase 2\n\n" + run_line + "\n## 验证", 1),
            ["Task 1.1 has no executable Run: command."],
            False,
        ),
        (
            "acceptance Run is outside the last task",
            plan_without_run + "\n" + run_line,
            ["Task 1.1 has no executable Run: command."],
            False,
        ),
        (
            "full command in acceptance is allowed",
            plan_with_run + "\n  Run: `go test ./...`\n",
            [],
            True,
        ),
        (
            "full go test rejected",
            with_run("go test ./..."),
            ["full-suite verification"],
            False,
        ),
        (
            "full go test -race rejected",
            with_run("go test -race ./... -run TestExample"),
            ["full-suite verification"],
            False,
        ),
        (
            "full go vet rejected",
            with_run("go vet ./..."),
            ["full-suite verification"],
            False,
        ),
        (
            "full gate wrapper rejected",
            with_run("bash openspec/scripts/run-gates.sh"),
            ["full-suite verification"],
            False,
        ),
        (
            "sequential workflow gate rejected",
            with_run("bash openspec/scripts/run-workflow-gates.sh && bash openspec/scripts/run-gates.sh"),
            ["full-suite verification"],
            False,
        ),
        (
            "scoped package pattern accepted",
            with_run("go test ./internal/module/example/... -run TestExample"),
            [],
            True,
        ),
        (
            "group clause rejected",
            selftest_plan("v3", ["代码规范 §3.1"], [("代码规范 §3.1", "通过", "示例")], True),
            ["叶子条款"],
            False,
        ),
        (
            "missing evidence row",
            selftest_plan("v3", clauses, rows[:1], True),
            ["missing a row"],
            False,
        ),
        (
            "verified with unverified row",
            selftest_plan(
                "v3",
                clauses,
                [rows[0], ("代码规范 §3.1.6", "未验证", "缺少说明")],
                True,
            ),
            ["must be 通过"],
            False,
        ),
        (
            "same implementer and reviewer",
            selftest_plan("v3", clauses, rows, True, "same-agent", "same-agent"),
            ["distinct implementer and reviewer"],
            False,
        ),
        (
            "free-form reviewed candidate rejected",
            selftest_plan("v3", clauses, rows, True, candidate="candidate-1"),
            ["复核候选", "complete Git tree ID"],
            False,
        ),
        (
            "short reviewed tree rejected",
            selftest_plan("v3", clauses, rows, True, candidate="tree:abc123"),
            ["复核候选", "complete Git tree ID"],
            False,
        ),
        (
            "sha256 reviewed tree accepted",
            selftest_plan("v3", clauses, rows, True, candidate="tree:" + "b" * 64),
            [],
            True,
        ),
        (
            "legacy v2 incomplete",
            selftest_plan("v2", clauses, rows, False),
            ["legacy plan-format v2 with incomplete tasks"],
            False,
        ),
        ("legacy v2 complete", selftest_plan("v2", clauses, rows, True), [], True),
    ]
    for name, text, expected, should_pass in cases:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / "tasks.md").write_text(text, encoding="utf-8")
            (directory / ".openspec.yaml").write_text(selftest_metadata(), encoding="utf-8")
            actual: List[str] = []
            warnings: List[str] = []
            test_plan_format(directory, actual, warnings)
            if should_pass and actual:
                failures.append(f"自检 {name} 应通过但失败: {actual}")
            if not should_pass and not all(any(token in message for message in actual) for token in expected):
                failures.append(f"自检 {name} 未产生预期失败 {expected}: {actual}")

    files_cases = [
        ("governance", "- Read: `docs/guide.md`\n- Test: 无", ""),
        ("docs", "- Generated: `docs/output.md`\n- Move: `docs/old.md` -> `docs/new.md`", ""),
        ("governance", "- Modify: docs/guide.md", "缺少反引号路径"),
        ("docs", "- Create: `C:/docs/guide.md`", "仓库相对路径"),
        ("governance", "- Modify: `docs/../guide.md`", "规范化文件路径"),
        ("docs", "- Create: `docs/`", "规范化文件路径"),
        ("governance", "- Test: `docs/*.md`", "包含不支持的字符"),
        ("docs", "- Rename: `docs/guide.md`", "必须用两个反引号路径"),
        ("docs", "- Move: `docs/guide.md` -> `docs/guide.md`", "源和目标路径不能相同"),
    ]
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        for change_type, files, expected in files_cases:
            text = selftest_plan("v3", ["无（治理任务）"], [], False, files=files).replace(
                "按 IMPLEMENTATION 读取《项目规范》《代码规范》。", "在实际工作树根按 AGENTS.md 的治理阶段读规。"
            )
            (directory / "tasks.md").write_text(text, encoding="utf-8")
            actual = []
            test_plan_format(directory, actual, [], change_type=change_type)
            if (expected and not any(expected in message for message in actual)) or (not expected and actual):
                failures.append(f"自检 {change_type} Files {files!r} 未得到预期结果 {expected!r}: {actual}")

        legacy = selftest_plan("v2", ["无（治理任务）"], [], True, files="- Modify: docs/guide.md")
        legacy = legacy.replace(
            "按 IMPLEMENTATION 读取《项目规范》《代码规范》。", "在实际工作树根按 AGENTS.md 的治理阶段读规。"
        )
        (directory / "tasks.md").write_text(legacy, encoding="utf-8")
        actual = []
        test_plan_format(directory, actual, [], change_type="docs")
        if actual:
            failures.append(f"自检已完成的 v2 文件裸路径应保留兼容读取: {actual}")

    policy_cases = [
        (
            "new incomplete v3 missing candidate marker",
            selftest_plan("v3", clauses, rows, False).replace("<!-- sdd-candidate-format: tree -->\n", ""),
            False,
            ["sdd-candidate-format: tree"],
            [],
        ),
        (
            "completed legacy v3 missing candidate marker",
            selftest_plan("v3", clauses, rows, True).replace("<!-- sdd-candidate-format: tree -->\n", ""),
            True,
            [],
            ["completed legacy v3"],
        ),
    ]
    for name, text, should_pass, expected_failures, expected_warnings in policy_cases:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / "change"
            directory.mkdir()
            (directory / "tasks.md").write_text(text, encoding="utf-8")
            (directory / ".openspec.yaml").write_text(selftest_metadata(), encoding="utf-8")
            actual_failures: List[str] = []
            actual_warnings: List[str] = []
            test_plan_format(directory, actual_failures, actual_warnings)
            if should_pass and actual_failures:
                failures.append(f"自检 {name} 应通过但失败: {actual_failures}")
            if not should_pass and not all(
                any(token in message for message in actual_failures) for token in expected_failures
            ):
                failures.append(f"自检 {name} 未产生预期失败 {expected_failures}: {actual_failures}")
            if not all(any(token in warning for warning in actual_warnings) for token in expected_warnings):
                failures.append(f"自检 {name} 未产生预期警告 {expected_warnings}: {actual_warnings}")

    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        (directory / "tasks.md").write_text(
            selftest_plan("v3", clauses, rows, True), encoding="utf-8"
        )
        actual = []
        test_plan_format(directory, actual, [])
        if not any(CHANGE_TYPE_METADATA_ERROR in message for message in actual):
            failures.append(
                f"自检 plan 缺少变更类型元数据时必须失败: {actual}"
            )

    attribution_baseline = """# 自检需求基线
## 1. 范围
- **纳入范围（In Scope）**：
  - `[R-01]` 示例治理目标
- **明确排除（Out of Scope）**：
  - 无
## 2. 规则与验收
- `BR-01` 示例规则
- `AC-01` 示例验收
"""
    skeleton = test_skeleton(Path(__file__).resolve().parents[2], [])

    ownership_cases = [
        ("valid business capability", selftest_ownership_design(), [], True),
        (
            "valid runtime mechanism",
            selftest_ownership_design(
                attribute="运行时机制",
                role="运行时能力域",
                path="framework/middleware/",
                state="机制运行态",
                rules="机制规则",
                use_case="机制生命周期",
                consumer="framework 请求管线与客户端请求",
                basis="§3.7.14；仅机制运行态，无业务规则",
            ),
            [],
            True,
        ),
        (
            "valid shared technical capability",
            selftest_ownership_design(
                attribute="共享技术能力",
                role="独立基础库",
                path="pkg/timewheel/",
                state="机制运行态",
                rules="机制规则",
                use_case="机制生命周期",
                consumer="业务模块经公开接口调用",
                basis="§3.6；零框架依赖通用技术库",
            ),
            [],
            True,
        ),
        (
            "business capability in framework",
            selftest_ownership_design(role="运行时能力域", path="framework/auth/"),
            ["must belong to 业务模块"],
            False,
        ),
        (
            "runtime mechanism declaring business state or rule",
            selftest_ownership_design(
                attribute="运行时机制",
                role="运行时能力域",
                path="framework/middleware/",
                state="业务状态：会话记录",
                rules="业务规则：续期与撤销",
                use_case="机制生命周期",
                consumer="framework 请求管线",
                basis="§3.7.14；通用机制",
            ),
            ["closed non-business markers"],
            False,
        ),
        (
            "runtime mechanism with business semantics without prefix",
            selftest_ownership_design(
                attribute="运行时机制",
                role="运行时能力域",
                path="framework/middleware/",
                state="会话记录、账号撤销代次与 refresh 摘要",
                rules="空闲/绝对时限、续期轮换、重用撤销",
                use_case="登录、会话校验、续期、退出、撤销",
                consumer="framework 请求管线",
                basis="§3.7.14；通用机制",
            ),
            ["closed non-business markers"],
            False,
        ),
        (
            "missing capability ownership block",
            selftest_ownership_design(include_block=False),
            ["exactly one bounded capability-ownership block"],
            False,
        ),
        (
            "duplicate capability ownership block",
            selftest_ownership_design() + selftest_ownership_design(),
            ["exactly one bounded capability-ownership block"],
            False,
        ),
        (
            "framework placement uncovered by ownership",
            selftest_ownership_design(
                placement_extra="| 中间件 | 运行时能力域 | `framework/middleware/` | §3.7 | 新增 |"
            ),
            ["must be covered by capability-ownership"],
            False,
        ),
        (
            "generic consumer word",
            selftest_ownership_design(consumer="所有模块"),
            ["must name concrete packages"],
            False,
        ),
        (
            "generic consumer phrase",
            selftest_ownership_design(consumer="所有模块都用"),
            ["must name concrete packages"],
            False,
        ),
        (
            "generic ownership basis",
            selftest_ownership_design(basis="通用"),
            ["must explain the capability nature"],
            False,
        ),
        (
            "generic ownership basis phrase",
            selftest_ownership_design(basis="所有模块都用"),
            ["must explain the capability nature"],
            False,
        ),
        (
            "malformed ownership header",
            selftest_ownership_design().replace(
                "| 能力/需求 | 能力属性 | 权威状态与存储载体 | 不变量与规则 | 业务用例/生命周期 | 主要消费方 | 判定角色 | 判定路径 | 依据 | 复核 |",
                "| 任意一 | 任意二 | 任意三 | 任意四 | 任意五 | 任意六 | 任意七 | 任意八 | 任意九 | 任意十 |",
            ),
            ["header must declare exactly"],
            False,
        ),
        (
            "missing concrete ownership path",
            selftest_ownership_design(path="-"),
            ["must name a concrete 判定路径"],
            False,
        ),
        (
            "narrow ownership path cannot cover broader placement",
            selftest_ownership_design(
                attribute="运行时机制",
                role="运行时能力域",
                path="framework/middleware/example.go",
                placement_path="framework/",
                state="机制运行态",
                rules="机制规则",
                use_case="机制生命周期",
                consumer="framework 请求管线与客户端请求",
                basis="§3.7.14；仅机制运行态与管线规则",
            ),
            ["must be covered by capability-ownership"],
            False,
        ),
        (
            "module attribution missing capability ownership reference",
            selftest_ownership_design(
                attribute="运行时机制",
                role="运行时能力域",
                path="framework/middleware/",
                state="机制运行态",
                rules="机制规则",
                use_case="机制生命周期",
                consumer="framework 请求管线与客户端请求",
                basis="§3.7.14；仅机制运行态与管线规则",
                attribution_basis="角色依据：§3.7.14",
            ),
            ["must reference its capability ownership decision"],
            False,
        ),
    ]
    for name, design_text, expected, should_pass in ownership_cases:
        actual = []
        test_capability_ownership(design_text, "code", skeleton, actual)
        if should_pass and actual:
            failures.append(f"自检 ownership {name} 应通过但失败: {actual}")
        if not should_pass and not all(any(token in message for message in actual) for token in expected):
            failures.append(f"自检 ownership {name} 未产生预期失败 {expected}: {actual}")

    runtime_fixture = {
        "attribute": "运行时机制",
        "role": "运行时能力域",
        "path": "framework/middleware/",
        "state": "机制运行态",
        "rules": "机制规则",
        "use_case": "机制生命周期",
        "consumer": "framework 请求管线与客户端请求",
        "basis": "§3.7.14；仅机制运行态与管线规则",
    }
    extra_ownership_cases = [
        (
            "valid lifecycle runtime mechanism",
            selftest_ownership_design(
                attribute="运行时机制",
                role="生命周期契约",
                path="framework/lifecycle/component.go",
                state="机制运行态",
                rules="机制规则",
                use_case="机制生命周期",
                consumer="framework/lifecycle 与组合根",
                basis="§3.7.14；组件启停、回滚与退出调度属于生命周期机制",
            ),
            [],
            True,
        ),
        (
            "non-business row with unrelated business content",
            selftest_ownership_design(
                **{
                    **runtime_fixture,
                    "state": "订单记录、支付流水",
                    "rules": "下单、支付、退款、库存扣减",
                    "use_case": "下单、支付、退款",
                }
            ),
            ["closed non-business markers"],
            False,
        ),
        (
            "prefixed mechanism still declares business state",
            selftest_ownership_design(
                **{
                    **runtime_fixture,
                    "state": "机制运行态：会话记录、账号撤销代次与 refresh 摘要",
                    "rules": "机制规则：空闲/绝对时限、续期轮换、重用撤销",
                    "use_case": "机制生命周期：登录、会话校验、续期、退出、撤销",
                }
            ),
            ["closed non-business markers"],
            False,
        ),
        (
            "prefixed mechanism fields still use business labels",
            selftest_ownership_design(
                **{
                    **runtime_fixture,
                    "state": "机制运行态：业务状态：会话记录",
                    "rules": "机制规则：业务规则：续期与撤销",
                    "use_case": "机制生命周期：业务用例：登录、续期、退出",
                }
            ),
            ["closed non-business markers"],
            False,
        ),
        (
            "module attribution negation does not reference ownership",
            selftest_ownership_design(
                **{**runtime_fixture, "attribution_basis": "不引用能力归属判定"}
            ),
            ["must reference its capability ownership decision"],
            False,
        ),
        (
            "module attribution pending reference",
            selftest_ownership_design(
                **{**runtime_fixture, "attribution_basis": "能力归属判定：待定"}
            ),
            ["must reference its capability ownership decision"],
            False,
        ),
        *[
            (
                f"module attribution invalid reference {invalid!r}",
                selftest_ownership_design(
                    **{**runtime_fixture, "attribution_basis": invalid}
                ),
                ["must reference its capability ownership decision"],
                False,
            )
            for invalid in (
                "能力归属判定：否",
                "能力归属判定：否定",
                "能力归属判定：拒绝",
                "不引用能力归属判定：见其他项",
                "能力归属判定：R-03",
                "能力归属判定：R-03；",
                "能力归属判定：R-03；无",
                "能力归属判定：R-03；未通过",
                "能力归属判定：BR-03；具体依据",
                "能力归属判定：R-030；具体依据",
                "否能力归属判定：R-03；具体依据",
            )
        ],
    ]
    for name, design_text, expected, should_pass in extra_ownership_cases:
        actual = []
        test_capability_ownership(design_text, "code", skeleton, actual)
        if should_pass and actual:
            failures.append(f"自检 ownership {name} 应通过但失败: {actual}")
        if not should_pass and not all(any(token in message for message in actual) for token in expected):
            failures.append(f"自检 ownership {name} 未产生预期失败 {expected}: {actual}")

    generic_phrases = [
        "所有模块都用",
        "所有模块都要用",
        "所有模块都要使用",
        "所有业务模块共用",
        "多个模块共同使用",
        "所有模块都需要用",
        "所有模块都需要使用",
        "各模块均需使用",
        "所有模块都要求使用",
        "全部模块均须使用",
    ]
    for phrase in generic_phrases:
        for field_name, expected_token in (
            ("consumer", "must name concrete packages"),
            ("basis", "must explain the capability nature"),
        ):
            actual = []
            test_capability_ownership(
                selftest_ownership_design(**{field_name: phrase}),
                "code",
                skeleton,
                actual,
            )
            if not any(expected_token in message for message in actual):
                failures.append(
                    f"自检 generic phrase {phrase} for {field_name} 未产生预期失败 "
                    f"{expected_token}: {actual}"
                )
    actual = []
    test_capability_ownership("", "governance", skeleton, actual)
    if actual:
        failures.append(f"自检 governance 不应要求 capability-ownership: {actual}")

    review_cases = [
        ("valid independent design review", selftest_design_review(), [], True),
        (
            "missing design review",
            "",
            ["exactly one bounded design-review block"],
            False,
        ),
        (
            "design author reviews own design",
            selftest_design_review(author="same-agent", reviewer="same-agent"),
            ["must be different"],
            False,
        ),
        (
            "design review not passed",
            selftest_design_review(conclusion="待复核"),
            ["must be 通过"],
            False,
        ),
    ]
    for name, design_text, expected, should_pass in review_cases:
        actual = []
        test_design_review(design_text, "code", actual)
        if should_pass and actual:
            failures.append(f"自检 design review {name} 应通过但失败: {actual}")
        if not should_pass and not all(any(token in message for message in actual) for token in expected):
            failures.append(f"自检 design review {name} 未产生预期失败 {expected}: {actual}")
    actual = []
    test_design_review("", "governance", actual)
    if actual:
        failures.append(f"自检 governance 不应要求 design-review: {actual}")

    boundary_cases = [
        (
            "framework task valid clauses",
            "- Modify: `framework/middleware/example.go`",
            [("项目规范", "3.4.9"), ("项目规范", "3.7.14")],
            [],
            True,
        ),
        (
            "packet task valid clauses",
            "- Modify: `framework/packet/refresh.proto`",
            [("项目规范", "3.4.9"), ("项目规范", "3.7.16")],
            [],
            True,
        ),
        (
            "shared path task valid clauses",
            "- Modify: `internal/shared/redis/helper.go`",
            [("项目规范", "3.4.9"), ("项目规范", "3.4.10")],
            [],
            True,
        ),
        (
            "framework task missing role boundary clause",
            "- Modify: `framework/middleware/example.go`",
            [("项目规范", "3.4.9")],
            ["role-boundary clause"],
            False,
        ),
        (
            "packet task missing packet admission clause",
            "- Modify: `framework/packet/refresh.proto`",
            [("项目规范", "3.4.9"), ("项目规范", "3.7.14")],
            ["must bind 项目规范 §3.7.16"],
            False,
        ),
        (
            "framework task missing business first clause",
            "- Modify: `framework/middleware/example.go`",
            [("项目规范", "3.7.16")],
            ["business-module-first ownership"],
            False,
        ),
    ]
    for name, files_text, refs, expected, should_pass in boundary_cases:
        task_text = selftest_plan("v3", ["项目规范 §3.4.9"], [], False, files=files_text)
        tasks = {task.task_id: parse_files(task).paths for task in iter_task_blocks(task_text)}
        actual = []
        test_task_boundary_bindings(tasks, skeleton, {"1.1": refs}, actual)
        if should_pass and actual:
            failures.append(f"自检 task boundary {name} 应通过但失败: {actual}")
        if not should_pass and not all(any(token in message for message in actual) for token in expected):
            failures.append(f"自检 task boundary {name} 未产生预期失败 {expected}: {actual}")

    runtime_design = selftest_ownership_design(
        attribute="运行时机制",
        role="运行时能力域",
        path="framework/middleware/example.go",
        state="机制运行态",
        rules="机制规则",
        use_case="机制生命周期",
        consumer="framework 请求管线与客户端请求",
        basis="§3.7.14；仅机制运行态与管线规则",
    )
    integration_design = runtime_design + "\n" + selftest_design_review()
    integration_tasks = selftest_plan(
        "v3",
        ["项目规范 §3.4.9", "项目规范 §3.7.14"],
        [
            ("项目规范 §3.4.9", "未验证", "待实施"),
            ("项目规范 §3.7.14", "未验证", "待实施"),
        ],
        False,
        files="- Modify: `framework/middleware/example.go`",
    )
    integration_baseline = """# 自检需求基线
<!-- run-mode: production -->
<!-- ruleset-version: 2026-12-15.5 -->
- **纳入范围（In Scope）**：
  - `[R-01]` 示例运行时机制
- **明确排除（Out of Scope）**：
  - 无
"""
    ownership_block_re = re.compile(
        r"^[ \t]*<!-- capability-ownership -->.*?^[ \t]*<!-- /capability-ownership -->[ \t]*\r?\n?",
        re.MULTILINE | re.DOTALL,
    )
    integration_cases = [
        ("valid code workflow artifacts", integration_design, [], True),
        (
            "missing ownership block",
            ownership_block_re.sub("", integration_design),
            ["exactly one bounded capability-ownership block"],
            False,
        ),
        (
            "missing design review block",
            runtime_design,
            ["exactly one bounded design-review block"],
            False,
        ),
    ]
    for name, design_text, expected, should_pass in integration_cases:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / ".openspec.yaml").write_text(selftest_metadata(), encoding="utf-8")
            (directory / "01-requirements-baseline.md").write_text(integration_baseline, encoding="utf-8")
            (directory / "design.md").write_text(design_text, encoding="utf-8")
            (directory / "tasks.md").write_text(integration_tasks, encoding="utf-8")
            actual = []
            warnings = []
            test_change_artifacts(
                Path(__file__).resolve().parents[2],
                directory,
                skeleton,
                False,
                actual,
                warnings,
            )
            if should_pass and actual:
                failures.append(f"自检 integration {name} 应通过但失败: {actual}")
            if not should_pass and not all(
                any(token in message for message in actual) for token in expected
            ):
                failures.append(f"自检 integration {name} 未产生预期失败 {expected}: {actual}")

    metadata_cases = [
        ("plain", selftest_metadata(), "code"),
        ("quoted", "x-change-type: 'governance'\n", "governance"),
        ("inline comment", "x-change-type: docs # docs-only\n", "docs"),
        ("missing key", "schema: openspec-ddd-enterprise\ncreated: 2026-12-16\n", ""),
        ("invalid value", "x-change-type: feature\n", ""),
        ("duplicate key", "x-change-type: code\nx-change-type: governance\n", ""),
        ("nested key", "nested:\n  x-change-type: code\n", ""),
    ]
    for name, metadata_text, expected in metadata_cases:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / ".openspec.yaml").write_text(metadata_text, encoding="utf-8")
            actual_type = get_change_type(directory)
            if actual_type != expected:
                failures.append(
                    f"自检 metadata {name} 期望 {expected!r}，实际 {actual_type!r}"
                )

    pre_task_cases = [
        ("valid code design before tasks", integration_design, "code", [], True),
        (
            "missing ownership block before tasks",
            ownership_block_re.sub("", integration_design),
            "code",
            ["exactly one bounded capability-ownership block"],
            False,
        ),
        (
            "missing design review block before tasks",
            runtime_design,
            "code",
            ["exactly one bounded design-review block"],
            False,
        ),
        (
            "missing design before tasks",
            None,
            "code",
            ["Code change requires design.md"],
            False,
        ),
        (
            "missing change type metadata before tasks",
            integration_design,
            "",
            [CHANGE_TYPE_METADATA_ERROR],
            False,
        ),
        (
            "invalid change type metadata before tasks",
            integration_design,
            "invalid",
            [CHANGE_TYPE_METADATA_ERROR],
            False,
        ),
    ]
    for name, design_text, metadata_value, expected, should_pass in pre_task_cases:
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / "01-requirements-baseline.md").write_text(integration_baseline, encoding="utf-8")
            if metadata_value:
                (directory / ".openspec.yaml").write_text(
                    selftest_metadata(metadata_value), encoding="utf-8"
                )
            if design_text is not None:
                (directory / "design.md").write_text(design_text, encoding="utf-8")
            actual = []
            warnings = []
            test_change_artifacts(
                Path(__file__).resolve().parents[2],
                directory,
                skeleton,
                False,
                actual,
                warnings,
            )
            if should_pass and actual:
                failures.append(f"自检 pre-task {name} 应通过但失败: {actual}")
            if not should_pass and not all(
                any(token in message for message in actual) for token in expected
            ):
                failures.append(f"自检 pre-task {name} 未产生预期失败 {expected}: {actual}")

    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        (directory / "01-requirements-baseline.md").write_text(integration_baseline, encoding="utf-8")
        (directory / "design.md").write_text(integration_design, encoding="utf-8")
        (directory / "tasks.md").write_text(
            "<!-- change-type: code -->\n" + integration_tasks, encoding="utf-8"
        )
        actual = []
        warnings = []
        test_change_artifacts(
            Path(__file__).resolve().parents[2],
            directory,
            skeleton,
            False,
            actual,
            warnings,
        )
        if not any(CHANGE_TYPE_METADATA_ERROR in message for message in actual):
            failures.append(
                "自检 legacy tasks marker 不应作为变更类型来源，缺少元数据必须失败: "
                f"{actual}"
            )

    attribution_cases = [
        ("platform role column", "独立基础库", [], True),
        (
            "combined platform role column",
            "平台底座、无业务模块（独立基础库）",
            ["must belong to a business module"],
            False,
        ),
    ]
    for name, role, expected, should_pass in attribution_cases:
        actual: List[str] = []
        test_attribution(
            selftest_attribution_design(role),
            attribution_baseline,
            skeleton,
            "code",
            actual,
        )
        if should_pass and actual:
            failures.append(f"自检 attribution {name} 应通过但失败: {actual}")
        if not should_pass and not all(any(token in message for message in actual) for token in expected):
            failures.append(f"自检 attribution {name} 未产生预期失败 {expected}: {actual}")
    if failures:
        for failure in failures:
            print(f"✗ {failure}", file=sys.stderr)
        return 1
    print("✓ check-workflow 自检通过")
    return 0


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
        "--require-acceptance",
        action="store_true",
        help="Require acceptance.md and a non-empty overall conclusion for code changes.",
    )
    parser.add_argument(
        "--require-implementation",
        action="store_true",
        help="Require every 'required' skeleton anchor to exist and be non-empty.",
    )
    parser.add_argument(
        "--list-clauses",
        action="store_true",
        help="List citable leaf rule clauses and exit.",
    )
    parser.add_argument(
        "--self-test",
        action="store_true",
        help="Run built-in checker self-tests and exit.",
    )
    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(sys.argv[1:] if argv is None else argv)

    root = Path(__file__).resolve().parents[2]
    if args.list_clauses:
        print_clause_catalog(load_rule_clauses(root))
        return 0
    if args.self_test:
        return run_self_test()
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

    if args.change_dir:
        directory = Path(args.change_dir)
        if directory.is_dir():
            test_change_artifacts(
                root,
                directory,
                skeleton,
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
