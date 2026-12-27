# Agate 安装、升级与卸载

[返回首页](../README.md) · [兼容性](COMPATIBILITY.md) · [版本记录](CHANGELOG.md) · [故障排查](TROUBLESHOOTING.md)

Agate 的命令行程序只有一个文件。安装程序和接入项目是两个独立步骤。安装后先检查实际运行的文件，再进入需要接入的项目运行 `init`。

| 手上的材料 | 从这里开始 | 需要核对 |
| --- | --- | --- |
| GitHub Releases 的压缩包 | [下载发布包](#下载发布包) | 同一版本 `checksums.txt` 中的**压缩包**摘要 |
| 已获取的项目源码 | [从源码构建](#从源码构建) | 源码来源、`cmd/root.go` 的版本和实际构建结果 |
| 项目脚本产出的 `bin/v<version>/` | [使用本地归档](#使用本地归档) | `BUILD-INFO` 和 `SHA256SUMS` 中的**可执行文件**摘要 |

运行预编译程序不需要安装 Go。使用 Git 私有排除、提交检查或推送检查时需要 Git。Git Hook 使用 Bash，Windows 可用 Git for Windows 提供的 Git Bash。运行动态验证时还要准备目标项目的工具链。安装示例使用用户目录，无需管理员权限。已有旧版请先看[升级和回退](#升级和回退)。

## 下载发布包

从 [GitHub Releases](https://github.com/Simon-yyy/Agate/releases) 选择确实存在且符合需求的版本，把对应的压缩包和同一页的 `checksums.txt` 下载到一个空目录，在该目录打开终端。不要把 GitHub 自动生成的 Source code 压缩包当作可执行程序包。若所需版本或平台没有发布附件，可从可信源码构建。

按[当前发布配置](../.goreleaser.yaml)，文件名中的 `<版本>` 通常省略标签开头的 `v`。Linux 和 macOS 可用 `uname -m` 查询架构。

| 系统 | 处理器 | 压缩包 |
| --- | --- | --- |
| Windows | x86-64 | `agate_<版本>_windows_amd64.zip` |
| Linux | x86-64 | `agate_<版本>_linux_amd64.tar.gz` |
| Linux | aarch64 | `agate_<版本>_linux_arm64.tar.gz` |
| macOS | Intel | `agate_<版本>_darwin_amd64.tar.gz` |
| macOS | Apple Silicon | `agate_<版本>_darwin_arm64.tar.gz` |

以下命令先按完整文件名核对 SHA-256，再只解出程序。校验失败、缺行或匹配多行时停止。摘要比对能检查下载内容是否与清单一致，清单和压缩包的来源也需要可信。

### Windows PowerShell

在带有 `tar.exe` 的 Windows 上执行。输入下载目录中的 ZIP 文件名，含扩展名，不含路径。

```powershell
& {
    $ErrorActionPreference = 'Stop'
    $pkg = Read-Host '请输入 ZIP 文件名'
    if ($pkg -cnotmatch '^agate_[0-9][A-Za-z0-9.+-]*_windows_amd64\.zip$') {
        throw '请检查 Windows amd64 压缩包文件名'
    }
    $pattern = '^([0-9a-fA-F]{64})\s+\*?' + [regex]::Escape($pkg) + '$'
    $rows = @(Select-String -LiteralPath .\checksums.txt -Pattern $pattern -CaseSensitive)
    if ($rows.Count -ne 1) { throw '校验清单中找不到唯一匹配项' }
    $actual = (Get-FileHash -LiteralPath $pkg -Algorithm SHA256).Hash
    if ($actual -ne $rows[0].Matches[0].Groups[1].Value) { throw 'SHA-256 不符' }
    if (Test-Path -LiteralPath .\agate.exe) { throw '请使用空的下载目录' }
    tar.exe -xf $pkg agate.exe
    if ($LASTEXITCODE -ne 0) { throw '解压失败' }
    .\agate.exe --version
}
```

### Linux 和 macOS

在 Bash 中执行。输入当前目录中下载的完整 `.tar.gz` 文件名。脚本会核对系统和当前进程架构。在 Apple Silicon 上通过 Rosetta 运行的终端可能报告 `x86_64`。

```bash
(
    set -eu
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) platform=linux_amd64 ;;
        Linux-aarch64|Linux-arm64) platform=linux_arm64 ;;
        Darwin-x86_64) platform=darwin_amd64 ;;
        Darwin-arm64) platform=darwin_arm64 ;;
        *) echo "未找到对应的发布平台" >&2; exit 1 ;;
    esac
    read -r -p '请输入压缩包文件名 ' pkg
    [[ "$pkg" =~ ^agate_[0-9][A-Za-z0-9.+-]*_"$platform"\.tar\.gz$ ]] || exit 1
    expected=$(awk -v name="$pkg" '{sub(/\r$/, "", $2); sub(/^\*/, "", $2)}
        $2 == name {print $1}' checksums.txt)
    if [[ $(uname -s) == Darwin ]]; then
        line=$(shasum -a 256 "$pkg")
    else
        line=$(sha256sum "$pkg")
    fi
    if [[ "$expected" != "${line%% *}" ]]; then
        echo "请检查清单和 SHA-256" >&2
        exit 1
    fi
    [[ ! -e agate && ! -L agate ]] || exit 1
    tar -xzf "$pkg" agate
    chmod u+x agate
    ./agate --version
)
```

核对显示的版本后，留在解压目录，继续[安装到用户目录](#安装到用户目录)。

## 从源码构建

使用 Go 1.21 或更高版本。先取得可信的 [Agate 源码](https://github.com/Simon-yyy/Agate)，进入包含 `go.mod`、`main.go` 和 `vendor/` 的仓库根目录。需要某个版本时，先确认当前检出的源码就是所需版本。本地尚未发布的改动需要对应工作区。

[go.mod](../go.mod) 声明的模块名为 `agate`，[main.go](../main.go) 引入 `agate/cmd`。GitHub 仓库地址与模块名不同，请在本地模块目录构建。下面用新的临时目录存放程序，避免覆盖项目已有的 `agate.exe` 或 `bin/agate.exe`。

**Windows PowerShell**

```powershell
$build = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
New-Item -ItemType Directory -Path $build -ErrorAction Stop | Out-Null
go build -mod=vendor -o (Join-Path $build 'agate.exe') ./main.go
if ($LASTEXITCODE -ne 0) { throw '构建失败' }
Set-Location -LiteralPath $build
.\agate.exe --version
```

**Linux 或 macOS**

```bash
build=$(mktemp -d) &&
    go build -mod=vendor -o "$build/agate" ./main.go &&
    cd "$build" &&
    ./agate --version
```

当前源码的默认输出为 `agate version 0.8.0`。构建成功后在该临时目录执行[安装步骤](#安装到用户目录)。

## 使用本地归档

拿到本地归档后，进入对应的 `bin/v<version>/`，先看 `BUILD-INFO`。`version` 是程序版本，`commit` 是基线提交，`source` 标明构建来源。`source=commit` 表示从指定提交导出的源码构建。`source=worktree` 和 `source=dirty-worktree` 表示从工作区构建，后者含未提交改动，仅检出基线提交无法保证复现。

| 平台 | 归档内程序 |
| --- | --- |
| Windows x86-64 | `windows/agate.exe` |
| Linux x86-64 | `linux/agate` |
| macOS Intel | `darwin/agate_amd64` |
| macOS Apple Silicon | `darwin/agate_arm64` |

- Windows 用 `Get-FileHash -LiteralPath .\windows\agate.exe -Algorithm SHA256`，与 `Get-Content .\SHA256SUMS` 中 `windows/agate.exe` 对应的完整摘要逐位比较。
- Linux 用 `sha256sum -c SHA256SUMS`，macOS 用 `shasum -a 256 -c SHA256SUMS`。这两个命令检查整套归档，需保留四个文件及原始相对路径。

首次安装时，确认摘要一致后，把本平台程序单独复制到空目录，Windows 命名为 `agate.exe`，其他系统命名为 `agate`。进入该目录，在 Linux 或 macOS 上执行 `chmod u+x agate`，再核对版本并[安装到用户目录](#安装到用户目录)。

### 核对同一版本的不同构建

**用目标平台程序的 SHA-256 区分构建。** 即使 `agate --version` 和 `BUILD-INFO` 完全相同，程序也可能包含不同的模板。例如 [v0.8.0 的两次本地构建](reviews/HarnessGate-v0.8.0-Upgrade-Verification-2026-12-26.html#current-sha256)就有不同的摘要。先选定要使用的那批归档，按上表校验程序，再核对终端实际调用的文件。

在 Windows PowerShell 中，留在归档目录运行以下只读命令。输出依次列出归档程序和当前终端调用的程序，请比较两行 `Hash` 的完整值。

```powershell
& {
    $cmd = Get-Command agate -ErrorAction Stop
    if ($cmd.CommandType -ne 'Application') {
        throw 'agate 未直接指向可执行文件，请先检查别名或函数'
    }
    Get-FileHash -LiteralPath '.\windows\agate.exe', $cmd.Path -Algorithm SHA256 -ErrorAction Stop |
        Format-List -Property Path, Hash
}
```

若命令被别名或函数覆盖，用 `Get-Command agate -All` 检查解析顺序，确认实际调用的程序后再计算摘要。Linux 和 macOS 用 `command -v agate` 确认路径，再分别用 `sha256sum` 或 `shasum -a 256` 计算已安装程序的摘要。

摘要一致时无需重装。若不一致，先检查 PATH 和编辑器、Git Hook 实际调用的路径。确定需要替换的文件后，按[升级和回退](#升级和回退)操作。

### 维护者重建本地归档

在源码仓库根目录运行 `.\scripts\archive.ps1` 或 `bash ./scripts/archive.sh` 会覆盖同版本的归档和清单。需要保留旧构建时，先备份整个 `bin/v<version>/` 目录。

- Windows 脚本还会刷新 `bin/agate.exe`，不会更新仓库根目录的 `agate.exe` 或用户安装目录中的程序。需要同步的副本应分别核对路径和摘要。
- 归档脚本不会改写个人全局规约或已有项目规则。`init` 优先读取[个人规约](CONFIGURATION.md#规则正文单独查找)。核对新程序后，在目标项目中用 `agate init -t codex --dry-run` 预览规约来源和差异，按实际工具替换 `codex`。
- 重建当前版本无需运行 `bump`。该脚本会修改源码版本，部分平台还会覆盖用户目录中的程序，发布参数还会触发 Git 操作。

## 安装到用户目录

仅在已校验或自行构建的程序所在目录执行。以下示例将程序装到 `~/.local/bin`，不覆盖已有文件。请整段执行，复制后会核对源文件与目标文件的版本输出，并检查命令实际指向的路径。PATH 调整仅在当前终端生效。

**Windows PowerShell**

```powershell
& {
    $ErrorActionPreference = 'Stop'
    $src = (Resolve-Path -LiteralPath .\agate.exe).ProviderPath
    $expected = & $src --version
    if ($LASTEXITCODE -ne 0 -or !$expected) { throw '无法核对源程序版本' }
    $bin = Join-Path $HOME '.local\bin'
    New-Item -ItemType Directory -Path $bin -Force | Out-Null
    $dest = Join-Path $bin 'agate.exe'
    [IO.File]::Copy($src, $dest, $false)
    $actual = & $dest --version
    if ($LASTEXITCODE -ne 0 -or $actual -cne $expected) { throw '安装后版本核对失败' }
    $previous = $env:Path
    try {
        $env:Path = "$bin;$previous"
        if ((Get-Command agate).Path -ne $dest) { throw 'agate 指向其他命令，请检查别名和 PATH' }
        "$dest  $actual"
    } catch {
        $env:Path = $previous
        throw
    }
}
```

**Linux 或 macOS**

```bash
(
    dest="$HOME/.local/bin/agate"
    expected=$(./agate --version) || exit 1
    [[ -n "$expected" ]] || exit 1
    mkdir -p "$HOME/.local/bin" || exit 1
    if [[ -e "$dest" || -L "$dest" ]]; then
        echo "目标已存在，请先按升级步骤备份" >&2
        exit 1
    fi
    install -m 755 ./agate "$dest" || exit 1
    actual=$("$dest" --version) || exit 1
    [[ "$actual" == "$expected" ]] || exit 1
    export PATH="$HOME/.local/bin:$PATH" || exit 1
    if [[ "$(command -v agate)" != "$dest" ]]; then
        echo "agate 指向其他命令，请检查别名和 PATH" >&2
        exit 1
    fi
    printf '%s  %s\n' "$dest" "$actual"
) && export PATH="$HOME/.local/bin:$PATH"
```

复制后若核对失败，目标文件可能已留在安装目录。先核查该文件和报错原因，再决定如何处理。需要长期使用时，在用户 PATH 或所用 Shell 的启动配置中加入该目录，重新打开终端和编辑器后再次检查。编辑器、Git 客户端与终端可能继承不同的 PATH。

## 接入项目

切换到准备接入的项目根目录。在已有仓库中先保存当前变更，记录 `git config --show-scope --get core.hooksPath` 的结果。未配置时该命令可能无输出。阅读[配置指南](CONFIGURATION.md)，确认项目脚本和验证命令可信。

```sh
agate detect --explain
agate init -t cursor --dry-run
```

预览时检查规约来源、目标、路径和冲突。`-t` 指工具名，可按实际需求替换为 `codex` 等。正式执行 `agate init -t cursor` 后会依次发生以下变化。

1. 写入或更新受管规则，根据原生计划合并宿主配置。已有文件中的手写内容应保留，更新已有原生配置时需核对备份。
2. 补齐 `.ignore`、`MAP.md`、`contexts/context.md`、`TASK.md` 和 `MEMORY.md`。
3. 在符合条件的非 Git 目录执行 `git init`。在仓库中更新 Git 私有排除项，并按策略安装 Git Hook，可能修改本地 `core.hooksPath`。

| 参数 | 控制的范围 |
| --- | --- |
| `--dry-run` | 只预览，不写规则、地图或 Git 配置 |
| `--no-git` | 跳过新建仓库。已有仓库仍可更新排除项并安装钩子 |
| `--no-hook` | 跳过本次 Git Hook 安装，已装钩子继续存在 |
| `--native-hooks=off` | 本次不装原生 Hook，不会移除已有配置 |
| `--allow-tracked` | 允许计划更新已跟踪的规则或原生配置。先审阅带此参数的预览，确认团队接受这些变更 |

初始化分步写入。若中途失败，前几步可能已生效。先重新预览，再用 `agate hook status`、`agate hook native status`、`agate isolate --dry-run` 和 `git status --short` 逐项核对。Git 状态不会列出所有被忽略的文件。客户端是否加载配置仍需在真实会话中检查。

## 升级和回退

**先备份旧版 Git Hook。** 在每个仓库用 `git rev-parse --git-common-dir` 定位 Git 公共目录，保存其中 `custom-hooks/` 下的 `pre-commit`、`pre-push`、安装元数据及已有备份，核对是否有手工修改。v0.7.0 等旧版脚本没有模板版本标记，安装记录也缺少脚本摘要。遇到这种组合时，当前程序会跳过摘要核验。仍带受管标记的旧脚本即使经过手改，也可能在重装时被覆盖、卸载时被移除。

1. 记录当前可执行路径、版本与 SHA-256。备份程序、团队和本机配置、助手规则、原生 Hook 配置及原始 Git Hook 路径。先做好新程序的校验，在临时目录直接运行它的 `--version`。
2. 暂停调用 Agate 的编辑器和自动任务。将旧程序移到保留的备份位置，按安装步骤把新程序放到原路径。若先前装在其他位置，沿用原位置或明确调整 PATH，避免混用多份副本。
3. 重开终端检查实际版本。逐仓库运行 `agate hook status`。如果提示脚本与当前版本不一致，审阅已有脚本后执行 `agate hook install` 并复查。Git Hook 优先查找 PATH 中的 `agate`，随后才尝试安装时记录的路径。
4. 对原目标重新执行 `init --dry-run`，检查个人规约是否覆盖内置正文、原生 Hook 的归属和配置差异。仅在计划符合预期时按原参数重新初始化。升级程序本身不会同步所有项目文件。
5. 在可信项目中按原验证流程检查。升级到 0.8.0 后，旧会话若缺少有效的授权摘要，需重新说明任务、读取上下文、登记方案、单独确认并读取确认轮次的新上下文。

需要回退时，暂停调用，恢复备份程序和本次升级实际改变的配置，复查两类 Hook 和客户端加载结果。不要用旧备份覆盖升级之后的其他人工改动。

## 卸载

先保留程序，在**每个已接入的仓库**按需撤回配置。多个 Git 工作树可能共用钩子目录，先核对影响范围，并按[升级和回退](#升级和回退)中的说明备份和检查旧版脚本。

| 需要撤回的内容 | 操作 |
| --- | --- |
| 原生 Hook | `agate hook native status` 查看归属。以 Cursor 为例，执行 `agate hook native rollback --host cursor`。仅移除可确认的受管条目。若配置已被 Git 跟踪，审阅后再决定是否加 `--allow-tracked` |
| 独立窗口视图 | `agate workspace restore -t cursor` 只处理指定视图。省略目标会检查全部视图，仅删除未手改的受管文件。自建或手改的文件会保留，即使返回冲突，其余符合条件的文件也可能已经删除 |
| Git Hook | `agate hook uninstall` 恢复备份并处理仍归 Agate 管理的本地钩子路径。随后用 `agate hook status` 和 `git config --show-scope --get core.hooksPath` 复查 |

若提示归属不明、脚本有改动或备份恢复失败，先保留程序并按[故障排查](TROUBLESHOOTING.md)核对。确认各仓库已解除依赖后，只移除安装时复制的那个可执行文件。若 PATH 目录还供其他程序使用，请保留该目录及其配置。

卸载钩子不会删除 Git 仓库，也不会自动清空规约、地图、任务记录、个人配置、报告或私有排除项。按安装前的记录逐项比对，保留团队内容和需要的审查证据。更多参数见[命令参考](CLI.md)。
