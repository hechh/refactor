"""Markdown fields shared by the workflow checker and SDD candidate tool."""

import re
from dataclasses import dataclass
from typing import Iterator


FENCE_LINE_RE = re.compile(r"^ {0,3}(?P<fence>`{3,}|~{3,})(?P<info>[^\r\n]*)", re.MULTILINE)
TASK_BLOCK_RE = re.compile(
    r"^### Task (?P<task_id>[A-Za-z0-9.]+):[^\r\n]*\r?\n"
    r"(?P<body>.*?)(?=^### Task |^##(?:[ \t]|\r?$)|\Z)",
    re.MULTILINE | re.DOTALL,
)
RUN_COMMAND_RE = re.compile(r"^[ \t]*Run:[ \t]*`([^`\r\n]+)`", re.MULTILINE)


@dataclass(frozen=True)
class TaskBlock:
    task_id: str
    start: int
    end: int
    text: str
    body: str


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
