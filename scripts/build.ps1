# 一键出可交付产物：格式检查 -> vet -> 测试 -> 带版本号构建 -> 用产物自己回报的版本核对。
#
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -Version 0.1.1 -OutDir dist
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1 -SkipTests     # 只赶产物
#
# 默认产出 build\remote-win-node.exe，带 -s -w -trimpath 与版本戳。
# -Version 是必填的：漏了就退出非 0 并告诉你 CHANGELOG 顶部是哪一版，不会拿一个默认值
# 造出自报旧版本号的产物。
# 任何一步失败就退出非 0，不会给你一个"构建成功了但版本没盖上"的产物。

[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$OutDir = "build",
    [string]$ExeName = "remote-win-node.exe",
    [switch]$SkipTests,
    [switch]$KeepDevStamp
)

$ErrorActionPreference = "Stop"
$env:PATH = "$env:USERPROFILE\sdk\go\bin;$env:PATH"

$repo = Split-Path -Parent $PSScriptRoot
Set-Location $repo

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Fail($msg) { Write-Host "!! $msg" -ForegroundColor Red; exit 1 }

# 版本必须显式给。脚本自己填一个默认值是最坏的设计：自检那一步拿脚本里的字符串和
# 产物自报的字符串比，两边来自同一个默认值，永远一致——于是一个 0.1.7 的代码库会
# 打出声称 0.1.0 的 exe，还显示"校验通过"。
$headVersion = ""
$changelog = Join-Path $repo "CHANGELOG.md"
if (Test-Path $changelog) {
    $m = Select-String -Path $changelog -Pattern "^##\s+(\d+\.\d+\.\d+)" | Select-Object -First 1
    if ($m) { $headVersion = $m.Matches[0].Groups[1].Value }
}
if ($Version -eq "") {
    Fail "必须显式给 -Version（不给就不构建，而不是猜一个）。CHANGELOG 顶部一节是 $headVersion，要发这一版就写 -Version $headVersion"
}
if ($Version -notmatch '^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$') {
    Fail "-Version 要写成 主.次.修订（可带 -后缀），收到的是 '$Version'。带空格或路径会让 -X 的值在半路断掉，构建照样成功但版本戳只剩一半"
}

$goVersion = (& go env GOVERSION) 2>$null
if (-not $goVersion) { Fail "找不到 go，先装 Go 或设好 PATH（本项目装在 \$env:USERPROFILE\sdk\go\bin）" }
Step "Go 工具链: $goVersion  仓库: $repo"

# 1) 格式。gofmt 只报告不改写，改没改由你决定。
Step "gofmt 检查"
$unformatted = & gofmt -l .
if ($LASTEXITCODE -ne 0) { Fail "gofmt 执行失败" }
if ($unformatted) {
    Write-Host "!! 这些文件没格式化，先跑 gofmt -w <文件>:" -ForegroundColor Red
    $unformatted | ForEach-Object { Write-Host "    $_" }
    exit 1
}

# 2) vet。项目里已知 9 处 unsafe.Pointer 误报（内存属于 Windows 全局堆或 COM 对象、与 GC 无关），
# 但只按消息文字过滤等于给这一类开了个无限额度：以后真多出一处没被人核对过的转换，也会被同一句
# 话顺手放过去。所以改成逐文件登记处数——多一处、少一处、换个文件报，都当场退非 0。
# 走 cmd /c 是因为 PS 5.1 会把原生命令的 stderr 变成错误记录，刷屏且吞掉原文。
Step "go vet"
$vetOut = (& cmd.exe /c "go vet ./... 2>&1") -join "`n"
$vetLines = @($vetOut -split "`n" | Where-Object { $_.Trim() -ne "" })
$knownUnsafe = [ordered]@{
    "internal\winshot\session_windows.go" = 1
    "internal\winshot\winshot_windows.go" = 1
    "internal\wininput\clipboard_windows.go" = 2
    "internal\winui\com_windows.go" = 5
}
$seenUnsafe = @{}
foreach ($line in @($vetLines | Where-Object { $_ -match "possible misuse of unsafe.Pointer" })) {
    $file = (($line -split ":")[0]).Trim() -replace "/", "\"
    if (-not $seenUnsafe.Contains($file)) { $seenUnsafe[$file] = 0 }
    $seenUnsafe[$file] = $seenUnsafe[$file] + 1
    if (-not $knownUnsafe.Contains($file)) {
        Fail "vet 在 $file 报了 unsafe.Pointer，这个文件不在已知误报名单里。先逐条确认是不是误报（内存归谁管、会不会被 GC 移动），确认完再登记到 $PSScriptRoot\build.ps1 与 README 的已知边界——别把消息过滤器放宽了直接放过"
    }
}
foreach ($file in $knownUnsafe.Keys) {
    $got = 0
    if ($seenUnsafe.Contains($file)) { $got = $seenUnsafe[$file] }
    if ($got -ne $knownUnsafe[$file]) {
        Fail "$file 的 unsafe.Pointer 是 $got 处，登记的是 $($knownUnsafe[$file]) 处。多了就是冒出了新的转换（逐条确认后再登记）；少了是那段代码被改了或删了，把名单和 README 一起更新"
    }
}
$unexpected = @($vetLines | Where-Object { $_ -notmatch "possible misuse of unsafe.Pointer" })
if ($LASTEXITCODE -ne 0 -and $unexpected.Count -gt 0) {
    Write-Host "!! go vet 有未预期的报告（已按名单核对过 unsafe.Pointer 误报）:" -ForegroundColor Red
    $unexpected | ForEach-Object { Write-Host "    $_" }
    exit 1
}

# 3) 测试。
if ($SkipTests) {
    Step "跳过测试（-SkipTests）"
} else {
    Step "go test ./..."
    & go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { Fail "测试没过，别急着发产物" }
}

# 4) 构建。版本戳里带构建时刻与工具链，方便事后确认"这台机器跑的到底是哪一次构建"。
#    戳里刻意不含空格：PS 5.1 往原生命令传内嵌引号会走样，-X 的值一旦带空格就会
#    被拆成两个 token，构建"成功"但版本戳只剩一半。
if (-not (Test-Path $OutDir)) { New-Item -ItemType Directory -Path $OutDir | Out-Null }
$target = Join-Path $OutDir $ExeName
$stamp = (Get-Date).ToString("yyyy-MM-ddTHH:mm:sszzz") + "/" + $goVersion
$ldflags = '-s -w -X remote-win-mcp/internal/node.Version=' + $Version
if ($KeepDevStamp) {
    # 留空不写 BuildStamp，产物自述 "undocumented build"，一眼看出是没走发布流程的临时构建。
    $stamp = "undocumented build"
} else {
    $ldflags += " -X remote-win-mcp/internal/node.BuildStamp=$stamp"
}
Step "构建 $target（Version=$Version）"
& go build -trimpath -ldflags $ldflags -o $target .
if ($LASTEXITCODE -ne 0) { Fail "构建失败" }
if (-not (Test-Path $target)) { Fail "go build 返回 0 但产物不在 $target" }

# 5) 自证：让产物自己报版本，别信脚本里的字符串。
Step "校验产物自述的版本"
$reported = (& $target version | Select-Object -First 1)
if ($reported -ne $Version) { Fail "产物报的是 $reported，脚本以为构建的是 $Version" }
$built = & $target version
Write-Host ($built | Select-Object -Skip 1 | ForEach-Object { "    $_" })
$json = & $target version --json | ConvertFrom-Json
if ($json.version -ne $Version) { Fail "version --json 与文本输出不一致" }
if ($json.executable -notmatch [regex]::Escape($ExeName)) { Fail "version --json 没报出 exe 路径: $($json.executable)" }
if ($json.build -ne $stamp) { Fail "版本戳没盖上去：产物报 $($json.build)，期望 $stamp" }

$sizeMB = [math]::Round((Get-Item $target).Length / 1MB, 1)
Step "完成：$target  $sizeMB MB"
Write-Host @"
    拷到被控机后先跑这两条：
      $ExeName version
      $ExeName selftest --out shot.png        # 出图说明截图能力可用；黑图=不在交互桌面
    起服务与部署见 scripts\install-node.ps1。
"@
