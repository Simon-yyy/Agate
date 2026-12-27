# 版本升级与可选的显式发布
param(
    [string]$Type = "patch",
    [switch]$Release
)
$ErrorActionPreference = "Stop"

function Invoke-CheckedGit {
    param([string[]]$GitArgs)
    $output = & git @GitArgs
    if ($LASTEXITCODE -ne 0) {
        throw "Git 步骤 $($GitArgs[0]) 失败，退出码 $LASTEXITCODE"
    }
    return $output
}
function Get-BumpStatus {
    return (Invoke-CheckedGit @("status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")) -join "`n"
}
function Assert-BumpClean {
    if (Get-BumpStatus) { throw "存在未提交变更 (uncommitted changes)，请先处理暂存、未暂存及未跟踪文件" }
}
function Assert-ReleaseCommit {
    Assert-BumpClean
    if ((Invoke-CheckedGit @("rev-parse", "--verify", "HEAD^{commit}")) -cne $commit -or
        (Invoke-CheckedGit @("symbolic-ref", "--short", "HEAD")) -cne $branch) {
        throw "发布分支或提交已变化"
    }
}

$rootFile = "cmd/root.go"
if (!(Test-Path -LiteralPath $rootFile -PathType Leaf) -or ((Get-Item -LiteralPath $rootFile).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
    throw "请从项目根目录运行，版本文件必须为普通文件"
}
Assert-BumpClean
$base = Invoke-CheckedGit @("rev-parse", "--verify", "HEAD^{commit}")
if ($base -cnotmatch '^[a-f0-9]{40}$') { throw "无法解析当前提交" }
$path = (Resolve-Path -LiteralPath $rootFile).Path
$utf8 = New-Object System.Text.UTF8Encoding($false)
$content = [IO.File]::ReadAllText($path, $utf8)
$matchesFound = [regex]::Matches($content, '(?m)^\s*(?:var |const )?version = "([0-9]+\.[0-9]+\.[0-9]+)"\s*$')
if ($matchesFound.Count -ne 1) { throw "无法解析当前版本" }
$match = $matchesFound[0].Groups[1]
$current = $match.Value
$major, $minor, $patch = $current.Split('.') | ForEach-Object { [int]$_ }
switch ($Type) {
    "patch" { $newVersion = "$major.$minor.$($patch + 1)" }
    "minor" { $newVersion = "$major.$($minor + 1).0" }
    "major" { $newVersion = "$($major + 1).0.0" }
    default { $newVersion = $Type -replace '^v','' }
}
if ($newVersion -notmatch '^[0-9]+\.[0-9]+\.[0-9]+\z' -or $newVersion -eq $current) { throw "无效或重复的版本号" }
if ($Release) {
    $branch = Invoke-CheckedGit @("symbolic-ref","--short","HEAD")
    if (!$branch) { throw "无法确定发布分支" }
    if (Invoke-CheckedGit @("tag","--list","v$newVersion")) { throw "标签已存在" }
}

Assert-BumpClean
if ((Invoke-CheckedGit @("rev-parse","--verify","HEAD^{commit}")) -cne $base -or [IO.File]::ReadAllText($path,$utf8) -cne $content) {
    throw "版本基线已变化"
}
$updated = $content.Remove($match.Index,$match.Length).Insert($match.Index,$newVersion)
[IO.File]::WriteAllText($path, $updated, $utf8)
Write-Host "已更新 v$current 至 v$newVersion"

if ($Release) {
    if ((Get-BumpStatus) -cne " M $rootFile" -or [IO.File]::ReadAllText($path,$utf8) -cne $updated) {
        throw "检测到预期版本修改以外的变更"
    }
    $expected = Invoke-CheckedGit @("hash-object",$rootFile)
    Invoke-CheckedGit @("add","--",$rootFile)
    if ((Invoke-CheckedGit @("rev-parse",":$rootFile")) -cne $expected) { throw "版本文件暂存内容异常" }
    Invoke-CheckedGit @("commit","--only","-m","发布 v$newVersion","--",$rootFile)
    $commit = Invoke-CheckedGit @("rev-parse","--verify","HEAD^{commit}")
    if ($commit -cnotmatch '^[a-f0-9]{40}$' -or (Invoke-CheckedGit @("rev-parse","$commit^")) -cne $base) {
        throw "提交基线异常"
    }
    $changed = @(Invoke-CheckedGit @("diff","--name-only",$base,$commit))
    if ($changed.Count -ne 1 -or $changed[0] -cne $rootFile -or
        (Invoke-CheckedGit @("rev-parse","${commit}:$rootFile")) -cne $expected) {
        throw "版本提交不符合预期"
    }
    Assert-ReleaseCommit
    & "$PSScriptRoot/archive.ps1" -Commit $commit
    Assert-ReleaseCommit
    Invoke-CheckedGit @("tag","-a","v$newVersion",$commit,"-m","发布 v$newVersion")
    if ((Invoke-CheckedGit @("rev-parse","refs/tags/v$newVersion^{commit}")) -cne $commit) {
        throw "标签与归档提交不一致"
    }
    $previousPush = $env:ALLOW_AUTOMATED_PUSH
    try {
        $env:ALLOW_AUTOMATED_PUSH = "1"
        Invoke-CheckedGit @("push","origin","${commit}:refs/heads/$branch")
        Invoke-CheckedGit @("push","origin","refs/tags/v$newVersion")
    } finally { $env:ALLOW_AUTOMATED_PUSH = $previousPush }
    Write-Host "已推送标签 v$newVersion"
} else {
    & "$PSScriptRoot/archive.ps1"
    Write-Host "本地版本升级完成 v$newVersion，未提交或推送"
}
