"""Markdown fields shared by the workflow checker and SDD candidate tool."""

import re
from dataclasses import dataclass, field
from typing import Dict, Iterator, List


FENCE_LINE_RE = re.compile(r"^ {0,3}(?P<fence>`{3,}|~{3,})(?P<info>[^\r\n]*)", re.MULTILINE)
TASK_BLOCK_RE = re.compile(
    r"^### Task (?P<task_id>[A-Za-z0-9.]+):[^\r\n]*\r?\n"
    r"(?P<body>.*?)(?=^### Task |^##(?:[ \t]|\r?$)|\Z)",
    re.MULTILINE | re.DOTALL,
)
RUN_COMMAND_RE = re.compile(r"^[ \t]*Run:[ \t]*`([^`\r\n]+)`", re.MULTILINE)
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
LEGACY_UNQUOTED_PATH_RE = re.compile(r"^[\w.-]+(?:/[\w.-]+)*/?$")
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


@dataclass(frozen=True)
class TaskBlock:
    task_id: str
    start: int
    end: int
    text: str
    body: str


class TaskFilesError(ValueError):
    """An invalid Files declaration in a task block."""


@dataclass
class TaskDeclarations:
    actions_by_path: Dict[str, List[str]] = field(default_factory=dict)
    rename_groups: List[List[str]] = field(default_factory=list)

    @property
    def paths(self) -> List[str]:
        return list(self.actions_by_path)


def validate_task_path(raw: str) -> str:
    path = raw.strip()
    if not path or path.startswith("/") or re.match(r"^[A-Za-z]:", path):
        raise TaskFilesError(f"任务路径必须是仓库相对路径: {raw!r}")
    if any(char in FORBIDDEN_PATH_CHARS for char in path):
        raise TaskFilesError(f"任务路径包含不支持的字符: {raw!r}")
    if any(part in {"", ".", ".."} for part in path.split("/")):
        raise TaskFilesError(f"任务路径必须是规范化文件路径且不能以 / 结尾: {raw!r}")
    return path


def parse_files(task: TaskBlock, *, allow_legacy_unquoted_paths: bool = False) -> TaskDeclarations:
    files_matches = TASK_FILES_RE.findall(task.body)
    if not files_matches:
        raise TaskFilesError(f"Task {task.task_id} 缺少 **Files:** 块")

    declarations = TaskDeclarations()
    errors: List[str] = []
    for files in files_matches:
        content = re.sub(r"<!--.*?-->", "", files, flags=re.DOTALL)
        for action, details in TASK_FILE_ENTRY_RE.findall(content):
            action_key = action.casefold()
            if action_key not in WRITE_ACTIONS:
                continue
            details = details.strip()
            if action_key == "test" and NO_TEST_FILE_RE.match(details):
                continue
            found = CODESPAN_RE.findall(details)
            if not found and allow_legacy_unquoted_paths and LEGACY_UNQUOTED_PATH_RE.fullmatch(details):
                found = [details]
            if not found:
                errors.append(f"Task {task.task_id} Files 的 {action} 条目缺少反引号路径: {details!r}")
                continue
            found_paths: List[str] = []
            for raw in found:
                try:
                    path = validate_task_path(raw)
                except TaskFilesError as exc:
                    errors.append(str(exc))
                    continue
                found_paths.append(path)
                declared_actions = declarations.actions_by_path.setdefault(path, [])
                if action_key not in declared_actions:
                    declared_actions.append(action_key)
            if action_key in {"rename", "move"}:
                if len(found_paths) != 2:
                    errors.append(
                        f"Task {task.task_id} Files 的 {action} 必须用两个反引号路径列出源和目标: {details!r}"
                    )
                elif found_paths[0] == found_paths[1]:
                    errors.append(f"Task {task.task_id} Files 的 {action} 源和目标路径不能相同: {details!r}")
                else:
                    declarations.rename_groups.append(found_paths)
    if errors:
        raise TaskFilesError("\n".join(errors))
    return declarations


def mask_fenced_code(text: str) -> str:
    """Hide example content while keeping source offsets for task edits."""
    chunks = []
    offset = 0
    fence_start = 0
    fence = ""
    for match in FENCE_LINE_RE.finditer(text):
        marker = match["fence"]
        if not fence:
            fence = marker
            fence_start = match.start()
        elif marker.startswith(fence) and not match["info"].strip():
            chunks.append(text[offset:fence_start])
            offset = match.end()
            chunks.append(re.sub(r"[^\r\n]", " ", text[fence_start:offset]))
            fence = ""
    if fence:
        chunks.append(text[offset:fence_start])
        chunks.append(re.sub(r"[^\r\n]", " ", text[fence_start:]))
    else:
        chunks.append(text[offset:])
    return "".join(chunks)


def iter_task_blocks(text: str) -> Iterator[TaskBlock]:
    for match in TASK_BLOCK_RE.finditer(mask_fenced_code(text)):
        start, end = match.span()
        yield TaskBlock(match["task_id"], start, end, text[start:end], match["body"])
