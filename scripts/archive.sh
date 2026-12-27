#!/usr/bin/env bash
# 指定提交时只编译该提交的归档。普通本地重建保留当前工作区输入并标明状态。
set -euo pipefail

COMMIT=$(git rev-parse --verify 'HEAD^{commit}')
[[ "$COMMIT" =~ ^[0-9a-f]{40}$ ]] || { echo "[FAIL] 无法解析当前提交" >&2; exit 1; }
STATUS=$(git status --porcelain=v1 --untracked-files=all --ignore-submodules=none)
STAGE=$(mktemp -d)
trap 'rm -rf -- "$STAGE"' EXIT
SOURCE=$PWD
SOURCE_KIND=worktree
if (( $# )); then
    [[ $# == 1 && "$1" == "$COMMIT" && -z "$STATUS" ]] || { echo "[FAIL] 发布提交或工作区状态已变化" >&2; exit 1; }
    SOURCE="$STAGE/source"
    SOURCE_KIND=commit
    mkdir "$SOURCE"
    git archive --format=tar "$COMMIT" | tar -xf - -C "$SOURCE"
elif [[ -n "$STATUS" ]]; then
    SOURCE_KIND=dirty-worktree
fi

VERSION=$(sed -nE 's/^[[:space:]]*(var |const )?version[[:space:]]*=[[:space:]]*"([0-9]+\.[0-9]+\.[0-9]+)"[[:space:]]*$/\2/p' "$SOURCE/cmd/root.go")
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "[FAIL] 版本号无效" >&2; exit 1; }
GO_VERSION=$(<"$SOURCE/.go-version")
GO_VERSION=${GO_VERSION%$'\r'}
[[ "$GO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "[FAIL] .go-version 必须指定完整的 Go 补丁版本" >&2; exit 1; }
export GOTOOLCHAIN="go$GO_VERSION" GOWORK=off GOFLAGS= CGO_ENABLED=0
ACTUAL_GO=$(cd "$SOURCE" && go env GOVERSION)
[[ "${ACTUAL_GO%$'\r'}" == "$GOTOOLCHAIN" ]] || { echo "[FAIL] 归档需要 $GOTOOLCHAIN，实际工具链为 $ACTUAL_GO" >&2; exit 1; }
TARGET_DIR="$PWD/bin/v$VERSION"
OUTPUT="$STAGE/output"
mkdir -p "$OUTPUT/windows" "$OUTPUT/linux" "$OUTPUT/darwin"
echo "=== [Agate 跨平台版本构建与归档] v$VERSION ($SOURCE_KIND, $GOTOOLCHAIN) ==="

build_target() {
    echo "构建 $1/$2 ..."
    (cd "$SOURCE" && GOOS="$1" GOARCH="$2" go build -trimpath -mod=vendor -ldflags="-s -w" -o "$OUTPUT/$3" main.go)
    [[ -s "$OUTPUT/$3" ]] || { echo "[FAIL] 未生成 $3" >&2; exit 1; }
}
build_target windows amd64 windows/agate.exe
build_target linux amd64 linux/agate
build_target darwin amd64 darwin/agate_amd64
build_target darwin arm64 darwin/agate_arm64

HEAD_NOW=$(git rev-parse --verify 'HEAD^{commit}')
STATUS_NOW=$(git status --porcelain=v1 --untracked-files=all --ignore-submodules=none)
[[ "$HEAD_NOW" == "$COMMIT" && "$STATUS_NOW" == "$STATUS" ]] || { echo "[FAIL] 构建期间提交或工作区状态已变化" >&2; exit 1; }
(
    cd "$OUTPUT"
    chmod +x linux/agate darwin/agate_amd64 darwin/agate_arm64
    printf 'version=%s\ncommit=%s\nsource=%s\ngo_version=%s\n' "$VERSION" "$COMMIT" "$SOURCE_KIND" "$GO_VERSION" > BUILD-INFO
    files=(windows/agate.exe linux/agate darwin/agate_amd64 darwin/agate_arm64)
    if command -v sha256sum >/dev/null; then
        sha256sum "${files[@]}" > SHA256SUMS
    else
        shasum -a 256 "${files[@]}" > SHA256SUMS
    fi
)
mkdir -p "$TARGET_DIR/windows" "$TARGET_DIR/linux" "$TARGET_DIR/darwin"
for file in windows/agate.exe linux/agate darwin/agate_amd64 darwin/agate_arm64 BUILD-INFO SHA256SUMS; do
    mv -f "$OUTPUT/$file" "$TARGET_DIR/$file"
done
echo "=== 归档完成，产物与摘要位于 $TARGET_DIR ==="
