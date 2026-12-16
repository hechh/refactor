#!/usr/bin/env bash
# 业务仓库统一门禁入口：先跑不依赖 Go 的工作流自检，再仅在存在 go.mod 时追加 Go 门禁。
# 纯工作流仓库没有 go.mod，可直接运行 run-workflow-gates.sh，或运行本脚本自动跳过 Go。
#
# 用法：bash openspec/scripts/run-gates.sh
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
cd "$root"

bash openspec/scripts/run-workflow-gates.sh

if [ ! -f go.mod ]; then
  echo "未发现 go.mod：工作流自检已完成，跳过 Go 业务门禁。"
  exit 0
fi

bash openspec/scripts/run-go-gates.sh
