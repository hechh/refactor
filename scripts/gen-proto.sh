#!/bin/sh
set -eu

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[ -f go.mod ] || fail 'Run scripts/gen-proto.sh from the repository root.'
check=false
if [ "${1:-}" = --check ]; then
    check=true
    shift
fi
[ "$#" -eq 1 ] || fail 'Usage: gen-proto.sh [--check] packet|protocol|model'
target=$1
case "$target" in
    packet)
        set -- framework/packet/error_code.proto framework/packet/envelope.proto
        allowed_outputs='framework/packet/error_code.pb.go framework/packet/envelope.pb.go'
        ;;
    protocol)
        set -- protobuf/proto/admin_protocol.proto protobuf/proto/error_code.proto
        allowed_outputs='protobuf/pb/admin_protocol.pb.go protobuf/pb/error_code.pb.go'
        ;;
    model)
        set -- protobuf/proto/admin_model.proto
        allowed_outputs='protobuf/pb/admin_model.pb.go'
        ;;
    *) fail 'Usage: gen-proto.sh [--check] packet|protocol|model' ;;
esac

# 版本头属于生成物内容；这里仅容许 Windows 可执行文件后缀的写法差异。
for tool in go protoc protoc-gen-go; do
    command -v "$tool" >/dev/null 2>&1 || fail "Missing tool: $tool"
done
compiler_version=$(protoc --version) || fail 'Could not query protoc version.'
compiler_version=$(printf '%s' "$compiler_version" | tr -d '\r')
[ "$compiler_version" = 'libprotoc 37.0-rc3' ] || fail "Expected protoc 37.0-rc3; got $compiler_version"
plugin_version=$(protoc-gen-go --version) || fail 'Could not query protoc-gen-go version.'
plugin_version=$(printf '%s' "$plugin_version" | tr -d '\r')
case "$plugin_version" in
    'protoc-gen-go v1.36.12'|'protoc-gen-go.exe v1.36.12') ;;
    *) fail "Expected protoc-gen-go v1.36.12; got $plugin_version" ;;
esac
module=$(go list -m) || fail 'Could not determine the Go module name.'

stage=$(mktemp -d "${TMPDIR:-/tmp}/gen-proto.XXXXXXXX") || fail 'Could not create the staging directory.'
publish=''
rollback=''
cleanup() {
    status=$?
    rollback_failed=false
    trap - 0
    if [ -n "$rollback" ]; then
        for path in $rollback; do
            if [ -f "$publish/old/$path" ]; then
                mv -f "$publish/old/$path" "$path" || rollback_failed=true
            else
                rm -f "$path" || rollback_failed=true
            fi
        done
    fi
    rm -rf "$stage" || status=1
    if [ "$rollback_failed" = true ]; then
        printf '%s\n' "Rollback incomplete; remaining backups: $publish/old" >&2
        exit 2
    fi
    if [ -n "$publish" ]; then
        rm -rf "$publish" || status=1
    fi
    exit "$status"
}
trap cleanup 0
trap 'exit 1' HUP INT TERM

generated=$stage/generated
mkdir "$generated"
if [ "$target" != packet ]; then
    set -- -I protobuf/proto "$@"
fi
protoc "$@" -I . --go_out="$generated" --go_opt="module=$module"
if [ "$target" = protocol ]; then
    go run -mod=readonly ./tools/rspgen "$generated/protobuf/pb/admin_protocol.pb.go"
fi

set -- $allowed_outputs
printf '%s\n' "$@" | LC_ALL=C sort > "$stage/allowed-output-list"
(cd "$generated" && find . ! -type d) > "$stage/entries"
sed 's|^\./||' "$stage/entries" | LC_ALL=C sort > "$stage/generated-output-list"
cmp -s "$stage/allowed-output-list" "$stage/generated-output-list" || fail "Unexpected generated file list for $target."
for path do
    [ ! -L "$generated/$path" ] && [ -s "$generated/$path" ] || fail "Invalid generated file: $path"
done

if [ "$check" = true ]; then
    # core.autocrlf 可能在检出时产生 CRLF 换行；这里只比较逻辑字节，不改写两份文件。
    cr=$(printf '\r')
    for path do
        [ -f "$path" ] || fail "Missing generated file: $path"
        sed "s/${cr}\$//" "$path" > "$stage/checkout-normalized"
        cmp -s "$generated/$path" "$stage/checkout-normalized" || fail "Generated file differs: $path"
    done
    printf '%s\n' "Generated files match: $target"
    exit 0
fi

# 先在仓库所在卷准备好全部替换文件与备份，再开始改动任何输出文件。
publish=$(mktemp -d ./.gen-proto.XXXXXXXX) || fail 'Could not create the publication directory.'
for path do
    dir=${path%/*}
    mkdir -p "$dir" "$publish/new/$dir" "$publish/old/$dir"
    cp "$generated/$path" "$publish/new/$path"
    if [ -L "$path" ]; then
        fail "Refusing to replace a symbolic link: $path"
    elif [ -f "$path" ]; then
        cp -p "$path" "$publish/old/$path"
    elif [ -e "$path" ]; then
        fail "Refusing to replace a non-file: $path"
    fi
done
for path do
    rollback="$path $rollback"
    mv -f "$publish/new/$path" "$path"
done
rollback=''
printf '%s\n' "Generated files published: $target"
