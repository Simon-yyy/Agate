#!/usr/bin/env bash
# 版本升级与可选的显式发布
set -euo pipefail
BUMP_TYPE=patch
DO_RELEASE=false
for arg in "$@"; do
    case "$arg" in
        --release|-r) DO_RELEASE=true ;;
        *) BUMP_TYPE="$arg" ;;
    esac
done

fail() { echo "[FAIL] $*" >&2; exit 1; }
check_clean() {
    local status
    status=$(git status --porcelain=v1 --untracked-files=all --ignore-submodules=none)
    [[ -z "$status" ]] || fail "存在未提交变更 (uncommitted changes)，请先处理暂存、未暂存及未跟踪文件"
}
check_commit() {
    check_clean
    [[ $(git rev-parse --verify 'HEAD^{commit}') == "$COMMIT" ]] || fail "发布提交已变化"
    [[ $(git symbolic-ref --short HEAD) == "$BRANCH" ]] || fail "发布分支已变化"
}

ROOT_FILE=cmd/root.go
[[ -f "$ROOT_FILE" && ! -L "$ROOT_FILE" ]] || fail "请从项目根目录运行，版本文件必须为普通文件"
check_clean
BASE=$(git rev-parse --verify 'HEAD^{commit}')
[[ "$BASE" =~ ^[0-9a-f]{40}$ ]] || fail "无法解析当前提交"
CURRENT_VERSION=$(sed -nE 's/^[[:space:]]*(var |const )?version = "([0-9]+\.[0-9]+\.[0-9]+)"[[:space:]]*$/\2/p' "$ROOT_FILE")
[[ "$CURRENT_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "无法解析当前版本"
IFS=. read -r MAJOR MINOR PATCH <<< "$CURRENT_VERSION"
case "$BUMP_TYPE" in
    patch) NEW_VERSION="$MAJOR.$MINOR.$((PATCH + 1))" ;;
    minor) NEW_VERSION="$MAJOR.$((MINOR + 1)).0" ;;
    major) NEW_VERSION="$((MAJOR + 1)).0.0" ;;
    *) NEW_VERSION="${BUMP_TYPE#v}" ;;
esac
[[ "$NEW_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && "$NEW_VERSION" != "$CURRENT_VERSION" ]] || fail "无效或重复的版本号"
if "$DO_RELEASE"; then
    BRANCH=$(git symbolic-ref --short HEAD)
    [[ -n "$BRANCH" ]] || fail "无法确定发布分支"
    TAGS=$(git tag --list "v$NEW_VERSION")
    [[ -z "$TAGS" ]] || fail "标签已存在"
fi

# 发布只接受预期的单文件版本差异；在提交前和提交后分别核实内容。
check_clean
[[ $(git rev-parse --verify 'HEAD^{commit}') == "$BASE" ]] || fail "版本基线已变化"
EDIT='s/^([[:space:]]*(var |const )?version = ")[0-9]+\.[0-9]+\.[0-9]+(".*)$/\1'"$NEW_VERSION"'\3/'
EXPECTED=$(git show "$BASE:$ROOT_FILE" | sed -E "$EDIT" | git hash-object --stdin)
if [[ "$OSTYPE" == darwin* ]]; then
    sed -E -i '' "$EDIT" "$ROOT_FILE"
else
    sed -E -i "$EDIT" "$ROOT_FILE"
fi
[[ $(git hash-object "$ROOT_FILE") == "$EXPECTED" ]] || fail "版本文件存在非预期差异"
echo "已更新 v$CURRENT_VERSION 至 v$NEW_VERSION"

if "$DO_RELEASE"; then
    CHANGES=$(git status --porcelain=v1 --untracked-files=all --ignore-submodules=none)
    [[ "$CHANGES" == " M $ROOT_FILE" ]] || fail "检测到版本文件以外的变更"
    git add -- "$ROOT_FILE"
    [[ $(git rev-parse ":$ROOT_FILE") == "$EXPECTED" ]] || fail "版本文件暂存内容异常"
    git commit --only -m "发布 v$NEW_VERSION" -- "$ROOT_FILE"
    COMMIT=$(git rev-parse --verify 'HEAD^{commit}')
    [[ "$COMMIT" =~ ^[0-9a-f]{40}$ && $(git rev-parse "$COMMIT^") == "$BASE" ]] || fail "提交基线异常"
    [[ $(git diff --name-only "$BASE" "$COMMIT") == "$ROOT_FILE" && $(git rev-parse "$COMMIT:$ROOT_FILE") == "$EXPECTED" ]] || fail "版本提交不符合预期"
    check_commit
    bash scripts/archive.sh "$COMMIT"
    check_commit
else
    bash scripts/archive.sh
fi

# macOS 归档没有无架构后缀的 agate，不能回退到旧目录中的同名文件。
case "$OSTYPE" in
    darwin*)
        case "$(uname -m)" in
            x86_64|amd64) LOCAL_FILE=darwin/agate_amd64 ;;
            arm64|aarch64) LOCAL_FILE=darwin/agate_arm64 ;;
            *) fail "归档完成，但当前 macOS 架构不受支持" ;;
        esac ;;
    linux*) LOCAL_FILE=linux/agate ;;
    *) LOCAL_FILE="" ;;
esac
if [[ -n "$LOCAL_FILE" ]]; then
    SRC="bin/v$NEW_VERSION/$LOCAL_FILE"
    [[ -f "$SRC" && -x "$SRC" ]] || fail "归档后本机同步失败，缺少可执行文件 $SRC"
    [[ $("$SRC" --version) == "agate version $NEW_VERSION" ]] || fail "本机归档版本与目标不符"
    mkdir -p "$HOME/.local/bin"
    cp -f "$SRC" "$HOME/.local/bin/agate"
    chmod +x "$HOME/.local/bin/agate"
    [[ $("$HOME/.local/bin/agate" --version) == "agate version $NEW_VERSION" ]] || fail "本机同步后版本校验失败"
    echo "本机已同步 v$NEW_VERSION"
fi

if "$DO_RELEASE"; then
    check_commit
    git tag -a "v$NEW_VERSION" "$COMMIT" -m "发布 v$NEW_VERSION"
    [[ $(git rev-parse "refs/tags/v$NEW_VERSION^{commit}") == "$COMMIT" ]] || fail "版本标签与归档提交不一致"
    ALLOW_AUTOMATED_PUSH=1 git push origin "$COMMIT:refs/heads/$BRANCH"
    ALLOW_AUTOMATED_PUSH=1 git push origin "refs/tags/v$NEW_VERSION"
    echo "已推送标签 v$NEW_VERSION"
else
    echo "本地版本升级完成 v$NEW_VERSION，未提交或推送"
fi
