#!/usr/bin/env bash
# 工作流自检子入口：检查规则、Schema 与候选工具本身，不依赖 go.mod 或 Go 工具链。
# 供 CI 分项、无 Go 环境或单独排查使用；本地全量由 run-gates.sh 调用，不应先于总入口单独运行。
#
# 用法：bash openspec/scripts/run-workflow-gates.sh
# 可用 PYTHON=/path/to/python3 覆盖 Python 解释器；未指定时依次探测 python3、python，
# 避免 Windows 上只有不可执行的 python3 占位程序时误报环境失败。
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
cd "$root"
export PYTHONDONTWRITEBYTECODE=1

if [ -n "${PYTHON:-}" ]; then
  py=$PYTHON
elif command -v python3 >/dev/null 2>&1 && python3 -c 'import sys; raise SystemExit(sys.version_info < (3, 9))' >/dev/null 2>&1; then
  py=python3
elif command -v python >/dev/null 2>&1 && python -c 'import sys; raise SystemExit(sys.version_info < (3, 9))' >/dev/null 2>&1; then
  py=python
else
  echo "未找到可执行的 Python 3.9+；请设置 PYTHON 指向实际解释器。" >&2
  exit 1
fi

if ! command -v openspec >/dev/null 2>&1; then
  echo "未找到 openspec CLI；请先安装 OpenSpec，再执行工作流自检。" >&2
  exit 1
fi

bash openspec/scripts/lint-rules.sh --self-test
"$py" -X utf8 openspec/scripts/check-workflow.py --self-test
openspec schema validate openspec-ddd-enterprise
"$py" -X utf8 -m unittest discover -s openspec/scripts -p "test_*.py"
