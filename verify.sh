#!/usr/bin/env bash
set -e

echo "=== [Agate 本地自检] ==="

# 1. 核心架构文件完备性检查
for f in "main.go" "go.mod" "vendor/modules.txt" "MAP.md" "contexts/context.md"; do
    if [ ! -f "$f" ]; then
        echo "[FAIL] 缺少核心架构文件: $f"
        exit 1
    fi
done

# 2. 若存在 go 编译器，执行单元测试与主程序构建校验
GO_BIN_CMD="${GO_BIN:-}"
if [ -z "$GO_BIN_CMD" ] && command -v go >/dev/null 2>&1; then
    GO_BIN_CMD="go"
fi

if [ -n "$GO_BIN_CMD" ]; then
    echo "正在运行单元测试套件..."
    "$GO_BIN_CMD" test -mod=vendor -v ./...
    echo "正在验证主程序编译构建..."
    "$GO_BIN_CMD" build -mod=vendor -o /dev/null main.go
else
    echo "[SKIP:NO_TOOLCHAIN] 未检测到 Go 编译器，跳过单元测试与主程序构建校验，静态结构完整"
    exit 3
fi

echo "[PASS] 本地交付物校验通过，结构完备"
exit 0
