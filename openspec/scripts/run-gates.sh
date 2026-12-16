#!/usr/bin/env bash
# 本地全量门禁唯一总入口：先跑不依赖 Go 的工作流自检，再仅在存在 go.mod 时追加 Go 门禁。
# 调用本入口一次即可，不要再在其前单独运行 run-workflow-gates.sh；CI 才按分项调用子入口。
# 纯工作流仓库没有 go.mod，本脚本会完成工作流自检并自动跳过 Go。
# 逐任务不运行本脚本；全量门禁在批次收敛后的 VERIFICATION 与 CI 执行。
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
