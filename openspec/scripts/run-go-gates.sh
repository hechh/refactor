#!/usr/bin/env bash
# 业务仓库 Go 门禁子入口：只处理依赖 go.mod 的代码规则与 Go 静态检查；本地全量由 run-gates.sh 调用，CI 分项直接调用。
# 工作流自检由 run-workflow-gates.sh 单独负责；总入口 run-gates.sh 会先执行它，CI 也先运行它再运行本脚本。
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
cd "$root"

if [ ! -f go.mod ]; then
  echo "未找到 go.mod：run-go-gates.sh 仅用于包含 Go 业务模块的仓库。" >&2
  exit 2
fi

bash openspec/scripts/lint-rules.sh
go run ./openspec/scripts/rulecheck
go vet ./...
