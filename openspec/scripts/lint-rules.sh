#!/usr/bin/env bash
# 机械规则检查：把可判定的规范条款做成可执行检查，避免同类违规靠人读发现。
#
# 覆盖条款：
#   R1 错误码不得写数值字面量            《代码规范》§6.3.3、《项目规范》§1.2
#   R2 不得定义与枚举同义的错误码常量      《项目规范》§1.2、《代码规范》§11
#   R3 导出接口以 I 开头                  《代码规范》§2.7
#   R4 pkg/ 不得依赖 framework|internal|cmd 《项目规范》§4.2
#   R5 生成物必须可重现且未被手改          《项目规范》§1.2
#
# 用法：
#   openspec/scripts/lint-rules.sh              # 检查当前工作树，任一项失败即非零退出
#   openspec/scripts/lint-rules.sh --self-test  # 用合成输入自检各检测器是否真的会命中
#
# 只做机械判定；语义条款仍由非实现者复核（《验收规范》§1）。
set -euo pipefail

root=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
cd "$root"

failures=0

pass() { echo "✓ $*"; }
fail() { echo "✗ $*" >&2; failures=$((failures + 1)); }

# _error_literal_pattern 匹配把数字直接当错误码传给承载层的写法。
_error_literal_pattern='uerror\.(New|Errorf|Wrapf)\([[:space:]]*-?[0-9]+'
# _synonym_constant_pattern 匹配「名字以 code 结尾且赋值为数字」的常量/变量。
# 只认以 code 结尾的名字（如 _UNKNOWN_CODE），避免把 _BUSINESS_CODE_FLOOR 这类区间边界误判为错误码。
_synonym_constant_pattern='^[[:space:]]*(const[[:space:]]+)?[A-Za-z_][A-Za-z0-9_]*code[[:space:]]*=[[:space:]]*-?[0-9]'
# _interface_pattern 匹配导出接口声明。
_interface_pattern='^type [A-Z][A-Za-z0-9]* interface'

# scan 在「受版本控制或未跟踪但未被忽略」的 Go 生产代码中搜索，输出 file:line:content。
# 用 git ls-files 而不是 grep -r，既排除构建产物与缓存，又不会漏掉尚未提交的新文件。
# 第二个参数传 i 时按大小写不敏感匹配（用于以 code 结尾的标识符）。
scan() {
  local pattern=$1
  local insensitive=${2:-}
  local flag=""
  [ -n "$insensitive" ] && flag="-i"
  local file
  while IFS= read -r file; do
    [ -f "$file" ] || continue
    grep -n $flag -E "$pattern" "$file" 2>/dev/null | sed "s|^|${file}:|" || true
  done < <(git ls-files -co --exclude-standard -- '*.go' | grep -vE '(_test\.go$|\.pb\.go$)' || true)
}

# check_error_literals 检查错误码字面量（R1）。
check_error_literals() {
  local hits
  hits=$(scan "$_error_literal_pattern")
  if [ -n "$hits" ]; then
    fail "R1 错误码使用了数值字面量（应使用 packet.ErrorCode_*）："
    echo "$hits" >&2
    return
  fi
  pass "R1 错误码未使用数值字面量"
}

# check_synonym_constants 检查与枚举同义的错误码常量（R2）。
check_synonym_constants() {
  local hits
  hits=$(scan "$_synonym_constant_pattern" i)
  if [ -n "$hits" ]; then
    fail "R2 存在与错误码枚举同义的常量/变量（应改用 packet.ErrorCode_*）："
    echo "$hits" >&2
    return
  fi
  pass "R2 未发现同义错误码常量"
}

# check_interface_prefix 检查导出接口命名（R3）。
check_interface_prefix() {
  local hits
  hits=$(scan "$_interface_pattern" | grep -vE '^[^:]+:[0-9]+:type I[A-Z]' || true)
  if [ -n "$hits" ]; then
    fail "R3 导出接口未以 I 开头："
    echo "$hits" >&2
    return
  fi
  pass "R3 导出接口均以 I 开头"
}

# check_pkg_dependencies 检查 pkg/ 依赖禁线（R4）。
check_pkg_dependencies() {
  local hits
  hits=$(go list -deps ./pkg/... 2>/dev/null | grep -E '^platform-admin/(framework|internal|cmd)(/|$)' || true)
  if [ -n "$hits" ]; then
    fail "R4 pkg/ 依赖了 framework|internal|cmd："
    echo "$hits" >&2
    return
  fi
  pass "R4 pkg/ 未依赖 framework|internal|cmd"
}

# check_generated 检查生成物可重现（R5）。缺少 protoc 工具链时跳过并说明原因，
# 因为该检查证明的是「生成结果与提交一致」，不是提交内容本身的正确性。
check_generated() {
  if [ ! -f scripts/generate-proto.sh ]; then
    echo "· R5 跳过：未发现 scripts/generate-proto.sh，当前仓库尚无协议生成链"
    return
  fi
  if ! command -v protoc >/dev/null 2>&1 || ! command -v protoc-gen-go >/dev/null 2>&1; then
    echo "· R5 跳过：未安装 protoc/protoc-gen-go，无法验证生成物可重现"
    return
  fi

  if ! scripts/generate-proto.sh >/dev/null 2>&1; then
    fail "R5 协议生成失败"
    return
  fi
  if [ -x scripts/generate-irsp.sh ] && ! scripts/generate-irsp.sh >/dev/null 2>&1; then
    fail "R5 响应接口实现生成失败"
    return
  fi
  if ! git diff --quiet -- framework/packet protobuf/pb 2>/dev/null; then
    fail "R5 生成物与重新生成结果不一致（生成物被手改或未提交）："
    git diff --stat -- framework/packet protobuf/pb 2>/dev/null >&2
    return
  fi
  pass "R5 生成物可重现且未被手改"
}

# self_test 用合成输入验证检测器确实会命中，防止检查因模式写错而永远通过。
self_test() {
  if printf '%s\n' 'return uerror.New(-1, "x")' | grep -qE "$_error_literal_pattern"; then
    pass "自检 R1 能识别错误码字面量"
  else
    fail "自检 R1 未能识别错误码字面量"
  fi
  if printf '%s\n' '_UNKNOWN_CODE = -1' | grep -qiE "$_synonym_constant_pattern"; then
    pass "自检 R2 能识别同义常量"
  else
    fail "自检 R2 未能识别同义常量"
  fi
  if printf '%s\n' 'type Module interface {' | grep -qE "$_interface_pattern" \
    && ! printf '%s\n' 'type Module interface {' | grep -qE '^type I[A-Z]'; then
    pass "自检 R3 能识别缺少 I 前缀的接口"
  else
    fail "自检 R3 未能识别缺少 I 前缀的接口"
  fi
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit "$failures"
fi

check_error_literals
check_synonym_constants
check_interface_prefix
check_pkg_dependencies
check_generated

if [ "$failures" -ne 0 ]; then
  echo "" >&2
  echo "规则检查失败：$failures 项。修复后再提交（《代码规范》§11）。" >&2
  exit 1
fi
echo "规则检查通过。"
