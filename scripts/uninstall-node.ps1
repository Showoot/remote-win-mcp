# 卸掉 install-node.ps1 装的东西：计划任务、防火墙规则、在跑的进程。
#
#   powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Ports 8765,8766
#   powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -Purge      # 连目录一起删
#
# 默认**不动** $InstallDir 里的 token.txt / audit.jsonl / shots —— 审计日志是事后追查的唯一凭据，
# 删它得显式说 -Purge。想看它打算干什么而不真动手：-DryRun。
# 需要管理员权限。

[CmdletBinding()]
param(
    [string]$TaskName = "remote-win-node",
    [string]$InstallDir = "C:\Tools\remote-win-node",
    [string[]]$Ports = @(),
    [string[]]$RuleNames = @(),
    [switch]$Purge,
    [switch]$DryRun
)

$ErrorActionPreference = "Stop"

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Warn($msg) { Write-Host "!! $msg" -ForegroundColor Yellow }

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$isAdmin = ([Security.Principal.WindowsPrincipal]$identity).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) { Write-Host "XX 需要管理员：删防火墙规则和计划任务都要。" -ForegroundColor Red; exit 1 }

if (@($Ports).Count -eq 0) { $Ports = @("8765") }
if (@($RuleNames).Count -eq 0) { $RuleNames = @($Ports | ForEach-Object { "remote-win-node-$_" }) }

# --- 1. 计划任务：先停再删 --------------------------------------------------

$task = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
if ($task) {
    Step "停止并删除计划任务 $TaskName（状态 $(($task.State))）"
    if ($DryRun) {
        Write-Host "    -DryRun：Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false"
    } else {
        Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
    }
} else {
    Warn "没有计划任务 $TaskName。同名任务在别的名字下？schtasks /query /fo list | findstr /i remote-win"
}

# --- 2. 在跑的进程 ----------------------------------------------------------

$live = @(Get-Process -Name "remote-win-node" -ErrorAction SilentlyContinue)
if (@($live).Count -gt 0) {
    Step "停掉进程 PID $($live.Id -join ', ')"
    if ($DryRun) { Write-Host "    -DryRun：Stop-Process -Id $($live.Id -join ',') -Force" }
    else { $live | Stop-Process -Force }
    Start-Sleep -Seconds 1
} else {
    Step "没有在跑的 remote-win-node 进程"
}

# --- 3. 防火墙规则 ----------------------------------------------------------

foreach ($rule in @($RuleNames)) {
    $out = (& netsh advfirewall firewall delete rule name="$rule") | Out-String
    if ($out -match 'Deleted\s+\d+\s+rule|删除了\s*\d+\s*条规则|No rules match|没有与指定标准相匹配') {
        $n = '0'
        if ($out -match '(?:Deleted|删除了)\s*(\d+)') { $n = $Matches[1] }
        Step "防火墙规则 $rule：删除 $n 条"
        if ($n -eq '0') { Warn "  $rule 本来就不存在（或者名字对不上，netsh 只认精确名字）" }
    } else {
        Warn "防火墙规则 $rule：netsh 返回看不懂，手工核对 netsh advfirewall firewall show rule name=all | findstr /i remote-win"
    }
}

# --- 4. 文件 ----------------------------------------------------------------

if (-not (Test-Path $InstallDir)) {
    Step "$InstallDir 不存在，没有文件要处理"
} elseif ($Purge) {
    $keep = @()
    foreach ($f in @('token.txt', 'audit.jsonl', 'run.log')) {
        $p = Join-Path $InstallDir $f
        if (Test-Path $p) { $keep += "$f $([math]::Round((Get-Item $p).Length/1KB)) KB" }
    }
    Warn ("要连目录一起删：$InstallDir（里面有 " + (($keep -join '，')) + "）")
    if ($DryRun) {
        Write-Host "    -DryRun：Remove-Item -Recurse -Force $InstallDir"
    } else {
        Remove-Item -Recurse -Force $InstallDir
        Step "已删除 $InstallDir —— 审计日志也一起没了，事后无法追查这台机器被调用过什么"
    }
} else {
    Step "保留 $InstallDir（token.txt / audit.jsonl / run.log / 截图）。确认不再需要审计记录后再 -Purge"
}

Write-Host @"
卸载完成。还剩下：
  - 若节点曾注册过全局热键，进程一停就没了，不用清理。
  - A 端条目还指着这个地址，记得在控制机删掉：qoderclicn mcp remove $TaskName --scope local
  - 重装请用 scripts\install-node.ps1（它会把同名任务与规则替换掉）。
"@
