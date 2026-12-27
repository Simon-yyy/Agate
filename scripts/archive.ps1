# 指定提交时只编译该提交的归档，普通本地构建另记工作区状态。
param([string]$Commit)
$ErrorActionPreference = "Stop"

function Get-ArchiveHead {
    $value = & git rev-parse --verify 'HEAD^{commit}'
    if ($LASTEXITCODE -ne 0 -or $value -cnotmatch '^[a-f0-9]{40}$') { throw "无法解析当前提交" }
    return $value
}
function Get-ArchiveStatus {
    $status = & git status --porcelain=v1 --untracked-files=all --ignore-submodules=none
    if ($LASTEXITCODE -ne 0) { throw "无法读取工作区状态" }
    return ($status -join "`n")
}

$goCmd = "go"
if ($env:GO_BIN -and (Test-Path -LiteralPath $env:GO_BIN -PathType Leaf)) {
    $goCmd = (Resolve-Path -LiteralPath $env:GO_BIN).Path
} elseif (!(Get-Command go -ErrorAction SilentlyContinue) -and $env:GOROOT) {
    $goCmd = Join-Path $env:GOROOT "bin\go.exe"
}
$head = Get-ArchiveHead
$status = Get-ArchiveStatus
$root = (Get-Location).Path
$source = $root
$kind = if ($status) { "dirty-worktree" } else { "worktree" }
$stage = Join-Path ([System.IO.Path]::GetTempPath()) ("agate-archive-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $stage | Out-Null
$previous = @{}
foreach ($key in "CGO_ENABLED", "GOOS", "GOARCH", "GOWORK", "GOFLAGS", "GOTOOLCHAIN") {
    $previous[$key] = [Environment]::GetEnvironmentVariable($key, "Process")
}
try {
    if ($PSBoundParameters.ContainsKey("Commit")) {
        if ($head -cne $Commit -or $status) { throw "发布提交或工作区状态已变化" }
        $source = Join-Path $stage "source"
        $kind = "commit"
        $zipPath = Join-Path $stage "source.zip"
        & git archive --format=zip "--output=$zipPath" $head
        if ($LASTEXITCODE -ne 0) { throw "导出指定提交失败" }
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [System.IO.Compression.ZipFile]::ExtractToDirectory($zipPath, $source)
    }
    $text = Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $source "cmd/root.go")
    $versions = [regex]::Matches($text, '(?m)^\s*(?:var |const )?version\s*=\s*"([0-9]+\.[0-9]+\.[0-9]+)"\s*$')
    if ($versions.Count -ne 1) { throw "版本号无效" }
    $version = $versions[0].Groups[1].Value
    $targetDir = Join-Path $root "bin/v$version"
    $output = Join-Path $stage "output"
    $targets = @(
        @("windows", "amd64", "windows/agate.exe"),
        @("linux",   "amd64", "linux/agate"),
        @("darwin",  "amd64", "darwin/agate_amd64"),
        @("darwin",  "arm64", "darwin/agate_arm64")
    )
    $checksums = @()
    $env:CGO_ENABLED = "0"
    $env:GOWORK = "off"
    $env:GOFLAGS = ""
    $goVersion = [IO.File]::ReadAllText((Join-Path $source ".go-version")).TrimEnd([char[]]"`r`n")
    if ($goVersion -cnotmatch '^[0-9]+\.[0-9]+\.[0-9]+\z') { throw ".go-version 必须指定完整的 Go 补丁版本" }
    $env:GOTOOLCHAIN = "go$goVersion"
    Push-Location -LiteralPath $source
    try {
        $actualGo = & $goCmd env GOVERSION
        if ($LASTEXITCODE -ne 0 -or $actualGo -cne $env:GOTOOLCHAIN) {
            throw "归档需要 $env:GOTOOLCHAIN，实际工具链为 $actualGo"
        }
        Write-Host "归档工具链 $actualGo"
        foreach ($target in $targets) {
            $env:GOOS = $target[0]
            $env:GOARCH = $target[1]
            $file = $target[2]
            $dest = Join-Path $output $file
            New-Item -ItemType Directory -Force -Path (Split-Path $dest) | Out-Null
            Write-Host "构建 $file ..."
            & $goCmd build -trimpath -mod=vendor -ldflags="-s -w" -o $dest main.go
            if ($LASTEXITCODE -ne 0) { throw "$file 构建失败，退出码 $LASTEXITCODE" }
            if ((Get-Item -LiteralPath $dest).Length -le 0) { throw "$file 为空" }
            $sha = [Security.Cryptography.SHA256]::Create()
            $stream = [IO.File]::OpenRead($dest)
            try {
                $hash = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace("-", "").ToLowerInvariant()
            } finally {
                $stream.Dispose()
                $sha.Dispose()
            }
            $checksums += "$hash  $file"
        }
    } finally { Pop-Location }
    if ((Get-ArchiveHead) -cne $head -or (Get-ArchiveStatus) -cne $status) { throw "构建期间提交或工作区状态已变化" }
    Set-Content -LiteralPath (Join-Path $output "BUILD-INFO") -Encoding ASCII -Value @("version=$version","commit=$head","source=$kind","go_version=$goVersion")
    Set-Content -LiteralPath (Join-Path $output "SHA256SUMS") -Encoding ASCII -Value $checksums
    foreach ($file in @(($targets | ForEach-Object { $_[2] })) + @("BUILD-INFO","SHA256SUMS")) {
        $dest = Join-Path $targetDir $file
        New-Item -ItemType Directory -Path (Split-Path $dest) -Force | Out-Null
        Move-Item -LiteralPath (Join-Path $output $file) -Destination $dest -Force
    }
    Write-Host "归档完成，产物与摘要位于 $targetDir"
    Copy-Item -LiteralPath (Join-Path $targetDir "windows/agate.exe") -Destination (Join-Path $root "bin/agate.exe") -Force
    Write-Host "已刷新 bin/agate.exe"
} finally {
    foreach ($key in $previous.Keys) {
        [Environment]::SetEnvironmentVariable($key, $previous[$key], "Process")
    }
    Remove-Item -LiteralPath $stage -Recurse -Force
}
