# Install jand for the current Windows user. Requires PowerShell 5.1 or later.
# JAND_INSTALL_DIR changes the destination; JAND_NO_SETUP=1 skips setup.
# The repository installer supports JAND_VERSION for older GitHub releases.
# Site installers pin an edition and version on the site that serves them.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$siteBase = ''
$siteVersion = ''
$edition = 'cn'
$repo = 'jaredchao/jand'
$fallbackVersion = 'v0.6.0'

function Localized([string]$Chinese, [string]$English) {
    if ($edition -eq 'global') { return $English }
    return $Chinese
}

$dir = if ($env:JAND_INSTALL_DIR) { $env:JAND_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\jand' }
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
    throw (Localized "目前只有 windows-amd64 发行包，本机架构为 $env:PROCESSOR_ARCHITECTURE" "Only Windows x64 is supported. Detected $env:PROCESSOR_ARCHITECTURE.")
}

if ($siteBase) {
    $version = $siteVersion
    $base = $siteBase
} else {
    $tag = $env:JAND_VERSION
    if (-not $tag) {
        try {
            $releases = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases?per_page=1" -Headers @{ 'User-Agent' = 'jand-installer' }
            $tag = @($releases)[0].tag_name
        } catch {
            Write-Warning (Localized "无法查询 GitHub 最新版本：$($_.Exception.Message)" "GitHub version lookup failed: $($_.Exception.Message)")
        }
        if (-not $tag) {
            $tag = $fallbackVersion
            Write-Warning (Localized "使用已发布的 ${tag}。可用 JAND_VERSION 指定版本。" "Using ${tag}. Set JAND_VERSION to select a release.")
        }
    }
    $version = $tag -replace '^v', ''
    $base = "https://github.com/$repo/releases/download/$tag"
}
$name = "jand-$version-windows-amd64"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("jand-" + [Guid]::NewGuid())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    Write-Host (Localized "下载 jand ${version}（windows-amd64）……" "Downloading jand $version for windows-amd64...")
    Invoke-WebRequest -Uri "$base/$name.zip" -OutFile "$tmp\$name.zip" -UseBasicParsing
    Invoke-WebRequest -Uri "$base/SHA256SUMS.txt" -OutFile "$tmp\SHA256SUMS.txt" -UseBasicParsing

    $want = @(Get-Content "$tmp\SHA256SUMS.txt" | Where-Object { ($_ -split '\s+')[1] -eq "$name.zip" } | ForEach-Object { ($_ -split '\s+')[0] })
    if ($want.Count -ne 1) { throw (Localized "校验清单缺少 $name.zip 或条目重复" "Expected exactly one checksum entry for $name.zip.") }
    $got = (Get-FileHash -Algorithm SHA256 "$tmp\$name.zip").Hash.ToLower()
    if ($want[0] -ne $got) { throw (Localized "校验不一致（期望 $($want[0])，实际 $got）" "Checksum mismatch (expected $($want[0]), got $got).") }
    Write-Host (Localized "校验通过（SHA-256 $got）" "Verified SHA-256 $got.")

    Expand-Archive -Path "$tmp\$name.zip" -DestinationPath $tmp
    $exe = Join-Path $tmp "$name\jand.exe"
    if (-not (Test-Path $exe -PathType Leaf)) { throw (Localized '压缩包里没有 jand.exe' 'The archive does not contain jand.exe.') }
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    Copy-Item $exe (Join-Path $dir 'jand.exe') -Force
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
$jand = Join-Path $dir 'jand.exe'
$actual = & $jand --version
Write-Host (Localized "已安装到 ${jand}（${actual}）" "Installed ${jand}, version ${actual}.")

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not (($userPath -split ';') -contains $dir)) {
    [Environment]::SetEnvironmentVariable('Path', ($(if ($userPath) { "$userPath;" } else { '' }) + $dir), 'User')
    Write-Host (Localized "已把 $dir 加入用户 PATH；新开的终端里可以直接用 jand。" "Added $dir to the user PATH. Open a new terminal to use jand.")
}
$env:Path = "$env:Path;$dir"
if ($env:JAND_NO_SETUP -eq '1' -or -not ((& $jand help) -match 'jand setup')) {
    Write-Host (Localized '接下来运行：jand setup' 'Next, run: jand setup')
} else {
    & $jand setup
}
