# 把节点装成"登录后自动起"的常驻任务：拷 exe -> 写 token -> 生成启动器 -> 防火墙放行 -> 计划任务 -> 自检。
#
#   # 管理员 PowerShell，在被控机上跑
#   powershell -ExecutionPolicy Bypass -File scripts\install-node.ps1 `
#     -AllowIps 192.0.2.0/24 -NodeName build-01
#
#   powershell -ExecutionPolicy Bypass -File scripts\install-node.ps1 `
#     -Listen 0.0.0.0:8765 -Enable screen,input,window,power,uia `
#     -ServeArg '--deny-tools','delete_file'      # 脚本没覆盖的开关原样附加
#
# 为什么是"登录时启动"而不是 Windows 服务：节点必须在坐在屏幕前那个用户的**已解锁交互会话**里跑。
# 服务账号 / session 0 里端口是通的、握手正常，只有截图全黑、SendInput 静默无效——所以这个脚本
# 拒绝用非交互身份注册任务，也不接受 -RunAsService 之类的东西。要常驻请用 -User 指定那个交互用户。
#
# 需要管理员权限（防火墙规则 + 计划任务）。卸载见 scripts\uninstall-node.ps1。

[CmdletBinding()]
param(
    [string]$Exe = "",
    [string]$InstallDir = "C:\Tools\remote-win-node",
    [string]$NodeName = "",
    [string]$Listen = "0.0.0.0:8765",
    [string[]]$AllowIps = @(),
    [switch]$AllowAnyIP,
    [string]$Enable = "screen,input,window,power,uia",
    [string]$AllowedHosts = "",
    [string]$SaveDir = "",
    [string]$Hotkey = "ctrl+alt+f9",
    [string]$Token = "",
    [string]$TokenFile = "",
    [string]$User = "",
    [string]$TaskName = "remote-win-node",
    [string[]]$ServeArg = @(),
    [switch]$NoStart,
    [switch]$Force
)

$ErrorActionPreference = "Stop"

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Warn($msg) { Write-Host "!! $msg" -ForegroundColor Yellow }
function Fail($msg) { Write-Host "XX $msg" -ForegroundColor Red; exit 1 }

# --- 0. 前置检查 ------------------------------------------------------------

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$isAdmin = ([Security.Principal.WindowsPrincipal]$identity).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $isAdmin) {
    Fail "需要管理员：防火墙规则和计划任务都要。开始菜单里右键 PowerShell -> 以管理员身份运行，再跑一次。"
}

$repo = Split-Path -Parent $PSScriptRoot
if (-not $Exe) { $Exe = Join-Path $repo "build\remote-win-node.exe" }
$resolved = Resolve-Path -ErrorAction SilentlyContinue $Exe
if (-not $resolved) { Fail "找不到可执行文件：$Exe。先在开发机上跑 scripts\build.ps1。" }
$Exe = $resolved.Path

$exeName = Split-Path -Leaf $Exe
$launcher = Join-Path $InstallDir "run-node.cmd"
$tokenPath = Join-Path $InstallDir "token.txt"
$runLog = Join-Path $InstallDir "run.log"
$exeInDir = Join-Path $InstallDir $exeName
if (-not $SaveDir) { $SaveDir = Join-Path $InstallDir "shots" }

# 端口从 --listen 里取，防火墙规则名和自检 URL 都要用。
$port = ($Listen -replace '^\[', '' -replace '^\*:', '0.0.0.0:')
$port = ($port -replace '^.*:', '')
if ($port -notmatch '^\d+$') { Fail "--listen 看不出端口：$Listen" }

# 节点自己会拒这个组合（只监听回环却配了来源 IP 白名单，远程机器根本连不上）。
# 在装的时候就说明白，而不是等自检 15 秒超时再靠猜。
if ($Listen -match '^(127\.|localhost|\[::1\]|::1)' -and @($AllowIps).Count -gt 0) {
    Fail "--listen $Listen 只听回环，而 --allow-ips 一旦有值节点就拒绝启动（远程机器连不上，白名单没意义）。装远程可达的节点用 -Listen 0.0.0.0:$port；只想本机自测就别用这个脚本。"
}

if (@($AllowIps).Count -eq 0 -and -not $AllowAnyIP) {
    Fail "没给 -AllowIps。不限来源 IP 的写法要显式点出来：加 -AllowAnyIP（节点会听任何能路由到这台机器 8765 的地址）。"
}
if ($AllowAnyIP) {
    Warn "不限制来源 IP：任何能连到 $Listen 的机器都只差一个 token。内网也别长期这么跑。"
}
if ($Enable -match '\bexec\b' -or $Enable -match '\bfs\b') {
    Warn "-Enable 含 exec/fs —— 拿到 token 的人在这台机器上就是远程 shell 加全盘读写。"
}
if ($Hotkey -eq "") { Warn "没设 -Hotkey：桌面上没有暂停热键，坐在机器前的人只能靠指示条或者杀进程。" }

# 本机 IPv4 只用来把 A 端配置与 -AllowedHosts 建议写全，不参与任何判定。
# 优先默认路由那张网卡，否则多机器（VPN / 虚拟网卡 / 容器）会挑出一个对外的假地址。
$lanIP = ""
try {
    $gwIf = @(Get-NetRoute -AddressFamily IPv4 -DestinationPrefix "0.0.0.0/0" -ErrorAction SilentlyContinue |
        Sort-Object RouteMetric)
    $cand = @(Get-NetIPAddress -AddressFamily IPv4 -ErrorAction SilentlyContinue |
        Where-Object { $_.IPAddress -notlike '127.*' -and $_.IPAddress -notlike '169.254.*' -and
                       $_.PrefixOrigin -ne 'WellKnown' })
    if (@($cand).Count -gt 0) {
        $pick = $cand[0]
        if (@($gwIf).Count -gt 0) {
            $byGw = @($cand | Where-Object { $_.ifIndex -eq $gwIf[0].ifIndex })
            if (@($byGw).Count -gt 0) { $pick = $byGw[0] }
        }
        $lanIP = $pick.IPAddress
    }
} catch { }

$suggestHosts = ""
if ($lanIP) { $suggestHosts = $lanIP + ":" + $port + ",localhost:" + $port }

if ($AllowedHosts -eq "") {
    Warn "没设 -AllowedHosts：拿别的 Host 头就能绕过同源判定（DNS rebinding）。建议加："
    if ($suggestHosts) { Write-Host ("    -AllowedHosts """ + $suggestHosts + """") }
    else { Write-Host ("    -AllowedHosts ""<本机IP>:" + $port + ",localhost:" + $port + """") }
}

# 已经在跑的节点会占住 exe 与端口。
$running = @(Get-Process -Name ($exeName -replace '\.exe$', '') -ErrorAction SilentlyContinue)
if (@($running).Count -gt 0) {
    if (-not $Force) { Fail "已有 $($exeName) 在跑（PID $($running.Id -join ', ')）。要么先跑 uninstall-node.ps1，要么加 -Force 让它停。" }
    Step "停掉在跑的节点 PID $($running.Id -join ', ')"
    $running | Stop-Process -Force
    Start-Sleep -Seconds 1
}

# 提前解析要跑节点的那个交互用户：既要拿它的 SID 给安装目录授权（节点得能写 audit.jsonl 和截图），
# 也要在注册任务之前确认这个名字写得通。
if (-not $User) { $User = $identity.Name }
try {
    $userSid = (New-Object Security.Principal.NTAccount $User).Translate([Security.Principal.SecurityIdentifier]).Value
} catch {
    Fail "-User $User 解析不到账号。用 whoami 看写法（DOMAIN\alias），或者直接不带 -User 用当前账号。"
}

# --- 1. 拷文件 --------------------------------------------------------------

Step "安装到 $InstallDir"
if (-not (Test-Path $InstallDir)) { New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null }
if (-not (Test-Path $SaveDir)) { New-Item -ItemType Directory -Path $SaveDir -Force | Out-Null }
Copy-Item $Exe $exeInDir -Force

# 任务是以 $User 的身份跑的，节点要能写 audit.jsonl / run.log / 截图目录。提权 shell 建出来的
# C:\Tools 常常只给管理员写权限，这一步漏了节点会在"启动失败"里报写不了审计。
& icacls $InstallDir /grant "*${userSid}:(OI)(CI)M" | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "给 $User 授 $InstallDir 写权限失败（icacls $LASTEXITCODE）" }

# --- 2. token ---------------------------------------------------------------

if ($TokenFile -ne "") {
    if (-not (Test-Path $TokenFile)) { Fail "-TokenFile 不存在：$TokenFile" }
    $Token = ([IO.File]::ReadAllText($TokenFile)).Trim()
    if ($Token -eq "") { Fail "$TokenFile 是空的" }
} elseif ($Token -eq "") {
    Step "生成 token"
    $Token = (& $exeInDir token | Select-Object -Last 1)
    if ($Token -notmatch '^[A-Za-z0-9._-]{16,}$') { Fail "生成 token 失败，拿到的是：$Token" }
}
# 只写文件，不打到屏幕上：终端记录会被复制粘贴带走。
[IO.File]::WriteAllText($tokenPath, $Token + "`n")

Step "收紧 token.txt 权限（只有本用户与管理员可读）"
$sid = $identity.User.Value
& icacls $tokenPath /inheritance:r /grant:r "*${sid}:F" "*S-1-5-32-544:F" | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "icacls 失败（$LASTEXITCODE），token 文件权限没收紧，别继续" }

# --- 3. 启动器 --------------------------------------------------------------

# 走 env 而不是 --token：命令行会留在进程列表与任务定义里，任何本地用户都能读到。
$argLines = @("--listen", $Listen)
if ($NodeName -ne "") { $argLines += @("--node-name", $NodeName) }
if (@($AllowIps).Count -gt 0) { $argLines += @("--allow-ips", ($AllowIps -join ",")) }
$argLines += @("--enable", $Enable)
if ($AllowedHosts -ne "") { $argLines += @("--allowed-hosts", $AllowedHosts) }
$argLines += @("--save-dir", $SaveDir, "--audit-log", (Join-Path $InstallDir "audit.jsonl"))
if ($Hotkey -ne "") { $argLines += @("--indicator-hotkey", $Hotkey) }
else { $argLines += @("--indicator-hotkey", '""') }   # 不传这个 flag 节点会自己默认 ctrl+alt+f9，"没有热键"必须显式写空
foreach ($extra in @($ServeArg)) {
    $pieces = "$extra" -split '\s+'
    foreach ($p in $pieces) { if ($p -ne "") { $argLines += $p } }
}

$cmd = @(
    '@echo off',
    'rem generated by install-node.ps1 - edit the serve args below, then re-run the task',
    'setlocal',
    'set "DIR=%~dp0"',
    'for /f "usebackq delims=" %%T in ("%DIR%token.txt") do set "REMOTE_WIN_MCP_TOKEN=%%T"',
    ('"%DIR%{0}" serve {1} 2>>"%DIR%run.log"' -f $exeName, ($argLines -join ' ')),
    'exit /b %ERRORLEVEL%'
) -join "`r`n"
# 用 ANSI 代码页写：cmd.exe 按 CP936 之类的本地编码读 .cmd，UTF-8 里的非 ASCII 路径会执行错。
[IO.File]::WriteAllText($launcher, $cmd + "`r`n", [Text.Encoding]::Default)
Step "启动器 $launcher"
Write-Host "    serve $($argLines -join ' ')"

# --- 4. 防火墙 --------------------------------------------------------------

$ruleName = "remote-win-node-$port"
Step "防火墙放行 TCP $port（规则名 $ruleName）"
& netsh advfirewall firewall delete rule name="$ruleName" | Out-Null   # 幂等：没有这条规则只会回一句 no match
$fw = @('advfirewall', 'firewall', 'add', 'rule', "name=$ruleName",
        'dir=in', 'action=allow', 'protocol=TCP', "localport=$port",
        'profile=domain,private,public', 'enable=yes')
if (@($AllowIps).Count -gt 0) { $fw += @('remoteip', ($AllowIps -join ',')) }
& netsh $fw | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "netsh 加规则失败（$LASTEXITCODE）" }
if (@($AllowIps).Count -gt 0) {
    Write-Host "    $ruleName：TCP $port 仅允许 $($AllowIps -join ', ')"
} else {
    Write-Host "    $ruleName：TCP $port 允许任意来源 IP"
}

# --- 5. 计划任务（登录时启动，交互身份）------------------------------------

Step "注册计划任务 $TaskName（$User 登录时启动）"
$action = New-ScheduledTaskAction -Execute $launcher -WorkingDirectory $InstallDir
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $User
$settings = New-ScheduledTaskSettingsSet -Hidden -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew `
    -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
# LogonType Interactive = 只在 $User 真的登录进桌面后才跑，绝不后台起成非交互身份。
# 注意 -LogonType 挂在 principal 上，Register-ScheduledTask 自己没这个参数（PS 5.1）。
$principal = New-ScheduledTaskPrincipal -UserId $User -LogonType Interactive
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger `
    -Settings $settings -Principal $principal -Force `
    -Description "remote-win-node MCP 节点（$NodeName），登录时启动。删它请用 scripts\uninstall-node.ps1。" | Out-Null

$consoleUser = (Get-CimInstance -ClassName Win32_ComputerSystem).UserName
if ($consoleUser -and ($consoleUser -ne $User)) {
    Warn "当前桌面登录的是 $consoleUser，任务用的是 $User —— 只有 $User 登录时节点才会起。"
} elseif (-not $consoleUser) {
    Warn "现在没有人在控制台登录。任务会在下一次 $User 登录时启动节点。"
}

# --- 6. 自检 ----------------------------------------------------------------

Step "自检"
$ver = & $exeInDir version
Write-Host ("    " + (($ver | Select-Object -First 2) -join "  |  "))
$png = Join-Path $InstallDir "install-selftest.png"
& $exeInDir selftest --out $png | Out-Null
if ($LASTEXITCODE -ne 0 -or -not (Test-Path $png)) {
    Fail "selftest 没出图（退出码 $LASTEXITCODE）。这台机器现在可能不在交互桌面，或者显卡走的是远程会话。"
}
$pngKB = [math]::Round((Get-Item $png).Length / 1KB)
Write-Host "    selftest 出图 $png（$pngKB KB）。全黑 = 不在已解锁的交互会话里，别往下查网络。"

if ($NoStart) {
    Step "已安装但没启动（-NoStart）。要起：schtasks /run /tn $TaskName"
} else {
    Step "启动任务并探活"
    Start-ScheduledTask -TaskName $TaskName
    $body = $null
    for ($i = 0; $i -lt 15; $i++) {
        Start-Sleep -Seconds 1
        try {
            $resp = Invoke-WebRequest -Uri "http://127.0.0.1:$port/healthz" `
                -Headers @{ Authorization = "Bearer $Token" } -UseBasicParsing -TimeoutSec 3
            $body = $resp.Content | ConvertFrom-Json
            break
        } catch { }
    }
    if (-not $body) {
        Warn "15 秒内 /healthz 没应答。看 $runLog 与 $InstallDir\audit.jsonl；端口占用？参数不对？"
        Write-Host ('    手工确认：schtasks /run /tn ' + $TaskName + ' 然后 curl -H "Authorization: Bearer <token>" http://127.0.0.1:' + $port + '/healthz')
    } else {
        Write-Host ("    node_name={0}  桌面={1}  interactive={2} same_session={3} 可注入={4} ({5})" -f `
            $body.node_name, $body.input_desktop, $body.interactive, $body.same_session, `
            $body.injectable, $body.reason)
        if (-not $body.interactive -or -not $body.same_session) {
            Warn "interactive/same_session 有一个是 false：锁屏或切换过用户了，注入不会生效。"
        }
    }
}

# --- 7. 下一步 --------------------------------------------------------------

$entryName = if ($NodeName) { $NodeName } else { 'win-node' }
$probeIP = if ($lanIP) { $lanIP } else { '<本机IP>' }

Write-Host @"

装好了。接下来：
  1) token 在 $tokenPath（脚本没往屏幕上打，只落在这个文件里）。拷到控制机，别贴进聊天窗口。
  2) 控制机 A 端加条目（<TOKEN> 换成文件里的内容）：
       qoderclicn mcp add-json $entryName '{"type":"http","url":"http://$probeIP`:$port/mcp","headers":{"Authorization":"Bearer <TOKEN>"}}' --scope local
     然后 /mcp reload。多台机器就在 fleet 清单里加同名条目（scripts\nodes.example.json）。
  3) 在 A 机上验一次防火墙真的过了（不是只有 127.0.0.1 能通）：
       curl -H "Authorization: Bearer <token>" http://$probeIP`:$port/healthz
     $probeIP 取的是默认路由那张网卡，多网卡（VPN/虚拟交换机）时自己核对 ipconfig。
  4) 告诉坐在被控机前的人：$Hotkey 暂停写操作，桌面上的指示条会跟着变。
  改参数：编辑 $launcher 再 schtasks /run /tn $TaskName（先 /end 更干净）。
  看运行日志：$runLog ；审计：$InstallDir\audit.jsonl
  卸载：powershell -ExecutionPolicy Bypass -File scripts\uninstall-node.ps1 -TaskName $TaskName -InstallDir $InstallDir
"@
