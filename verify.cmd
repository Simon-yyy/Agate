@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul

echo === [Agate 本地自检] ===

:: 1. 核心架构文件完备性检查
if not exist "main.go" (
    echo [FAIL] 缺少核心架构文件: main.go
    exit /b 1
)
if not exist "go.mod" (
    echo [FAIL] 缺少核心架构文件: go.mod
    exit /b 1
)
if not exist "vendor\modules.txt" (
    echo [FAIL] 缺少核心架构依赖: vendor\modules.txt
    exit /b 1
)
if not exist "MAP.md" (
    echo [FAIL] 缺少导航地图文件: MAP.md
    exit /b 1
)
if not exist "contexts\context.md" (
    echo [FAIL] 缺少技术契约文件: contexts\context.md
    exit /b 1
)

:: 2. Auto detect Go compiler (Support custom GO_BIN, system PATH or GOROOT)
set "HAS_GO=0"
if not "%GO_BIN%"=="" (
    set "GO_CMD=%GO_BIN%"
    set "HAS_GO=1"
) else (
    where go >nul 2>&1
    if not errorlevel 1 (
        set "GO_CMD=go"
        set "HAS_GO=1"
    ) else if not "%GOROOT%"=="" (
        if exist "%GOROOT%\bin\go.exe" (
            set "GO_CMD=%GOROOT%\bin\go.exe"
            set "HAS_GO=1"
        )
    )
)

if not "%HAS_GO%"=="1" goto :no_toolchain

echo 正在运行单元测试套件...
call "%GO_CMD%" test -mod=vendor -v ./...
if errorlevel 1 (
    echo [FAIL] 单元测试执行失败
    exit /b 1
)
echo 正在验证主程序构建编译...
if not defined TEMP exit /b 1
if not exist "%TEMP%\." exit /b 1
set "VERIFY_ID="
for /f %%G in ('powershell.exe -NoProfile -NonInteractive -Command "[guid]::NewGuid().ToString()"') do set "VERIFY_ID=%%G"
if not defined VERIFY_ID exit /b 1
set "VERIFY_DIR=%TEMP%\agate-verify-%VERIFY_ID%"
mkdir "%VERIFY_DIR%" 2>nul || (
    echo [FAIL] 无法独占创建构建临时目录
    exit /b 1
)
set "VERIFY_BIN=%VERIFY_DIR%\agate.exe"
if exist "%VERIFY_BIN%" exit /b 1
call "%GO_CMD%" build -mod=vendor -o "%VERIFY_BIN%" main.go
set "BUILD_RESULT=%ERRORLEVEL%"
if not exist "%VERIFY_BIN%" set "BUILD_RESULT=1"
for %%F in ("%VERIFY_BIN%") do set "VERIFY_ATTR=%%~aF"
if "%VERIFY_ATTR:~0,1%"=="d" exit /b 1
if exist "%VERIFY_BIN%" del /q "%VERIFY_BIN%"
rmdir "%VERIFY_DIR%" || exit /b 1
if not "%BUILD_RESULT%"=="0" (
    echo [FAIL] 主程序编译失败
    exit /b 1
)

echo [PASS] 本地交付物校验通过，结构完备
exit /b 0

:no_toolchain
echo [SKIP:NO_TOOLCHAIN] 未检测到 Go 编译器，跳过单元测试与主程序构建校验，静态结构完整
exit /b 3
