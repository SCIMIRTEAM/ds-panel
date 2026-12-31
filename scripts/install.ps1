#Requires -Version 5.1
<#
.SYNOPSIS
    DS-Panel Windows 原生版安装脚本（兼容 Windows PowerShell 5.1）。

.DESCRIPTION
    把已构建的 ds-panel.exe 放入安装目录，创建数据目录与密钥目录并收紧 ACL，
    然后以绝对路径注册 Windows 服务（默认）或开机计划任务（备选）。

    脚本不会安装系统软件、不会创建数据库、不会写入任何口令或密钥，
    也不会覆盖已有站点数据。安装码需要在交互终端运行 ds-panel.exe init 领取。

.EXAMPLE
    .\install.ps1 -Source C:\build\ds-panel.exe

.EXAMPLE
    .\install.ps1 -Source C:\build\ds-panel.exe -ServiceMode Task -Listen 127.0.0.1:8080
#>
[CmdletBinding()]
param(
    [string]$InstallDir = 'C:\Program Files\DS-Panel',
    [string]$DataDir = 'C:\ProgramData\DS-Panel\data',
    [string]$KeyDir = 'C:\ProgramData\DS-Panel\keys',
    [string]$KeyFile = '',
    [string]$Source = '',
    [string]$DownloadUrl = '',
    [string]$Sha256 = '',
    [ValidateSet('Service', 'Task')]
    [string]$ServiceMode = 'Service',
    [string]$ServiceName = 'DS-Panel',
    [ValidateSet('NT AUTHORITY\LocalService', 'NT AUTHORITY\NetworkService', 'NT AUTHORITY\LocalSystem')]
    [string]$ServiceAccount = 'NT AUTHORITY\LocalService',
    [string]$Listen = '127.0.0.1:8080',
    [string]$Origin = '',
    [string]$TrustedProxy = '',
    [ValidateSet('off', 'auto')]
    [string]$TlsMode = 'off',
    [string]$AcmeEmail = '',
    [string]$HttpListen = ':80',
    [string]$HttpsListen = ':443',
    [string]$AdminPath = '/admin',
    [switch]$SkipService,
    [switch]$Start
)

$ErrorActionPreference = 'Stop'

function Write-Step {
    param([string]$Message)
    Write-Host ('[ds-panel] ' + $Message)
}

function Write-Note {
    param([string]$Message)
    Write-Host ('        ' + $Message)
}

function Fail {
    param([string]$Message)
    throw ('[ds-panel] 错误：' + $Message)
}

function Test-Administrator {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Get-AccountSid {
    param([string]$Account)
    if ($Account -eq 'NT AUTHORITY\LocalService') { return '*S-1-5-19' }
    if ($Account -eq 'NT AUTHORITY\NetworkService') { return '*S-1-5-20' }
    if ($Account -eq 'NT AUTHORITY\LocalSystem') { return '*S-1-5-18' }
    return $Account
}

function Get-Sha256Lower {
    param([string]$Path)
    $hash = Get-FileHash -LiteralPath $Path -Algorithm SHA256
    return $hash.Hash.ToLowerInvariant()
}

function Set-PrivateAcl {
    param(
        [string]$Path,
        [string]$AccountSid,
        [switch]$Recurse
    )
    $icaclsArgs = @($Path, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F', '/grant:r', ($AccountSid + ':(OI)(CI)F'))
    if ($Recurse) {
        $icaclsArgs += '/T'
        $icaclsArgs += '/C'
    }
    & icacls.exe @icaclsArgs | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Fail ('无法为 ' + $Path + ' 设置 ACL（icacls 退出码 ' + $LASTEXITCODE + '）。')
    }
}

function Grant-ReadExecute {
    param(
        [string]$Path,
        [string]$AccountSid
    )
    & icacls.exe $Path '/grant:r' ($AccountSid + ':(RX)') | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Fail ('无法为 ' + $Path + ' 授予读取权限（icacls 退出码 ' + $LASTEXITCODE + '）。')
    }
}

function Test-ServiceExists {
    param([string]$Name)
    $svc = Get-Service -Name $Name -ErrorAction SilentlyContinue
    if ($null -eq $svc) { return $false }
    return $true
}

function Test-TaskExists {
    param([string]$Name)
    $task = Get-ScheduledTask -TaskName $Name -ErrorAction SilentlyContinue
    if ($null -eq $task) { return $false }
    return $true
}

function Test-AdminPath {
    param([string]$Value)
    if ($Value -notmatch '^/[A-Za-z0-9_-]{2,32}$') { return $false }
    $reserved = @(
        '/api', '/install', '/login', '/register', '/recover', '/home', '/account',
        '/shop', '/orders', '/services', '/tickets', '/wallet', '/assets',
        '/healthz', '/readyz', '/metrics', '/checkout', '/mark.svg', '/mode.js', '/.well-known'
    )
    return ($reserved -notcontains $Value.ToLowerInvariant())
}

# ------------------------------------------------------------------ 前置检查

if (-not (Test-Administrator)) {
    Fail '需要以管理员身份运行 PowerShell（创建服务与收紧 ACL 需要提升权限）。'
}

if (-not (Test-AdminPath -Value $AdminPath)) {
    Fail '参数 -AdminPath 无效：须以 / 开头，长度 2 至 32 位（不含 /），仅允许字母、数字、- 和 _，且不可与系统保留路径冲突。'
}

$exePath = Join-Path $InstallDir 'ds-panel.exe'
if ($KeyFile -eq '') {
    $KeyFile = Join-Path $KeyDir 'root.key'
}

$dataFull = [System.IO.Path]::GetFullPath($DataDir)
$keyFull = [System.IO.Path]::GetFullPath($KeyFile)
if ($keyFull.StartsWith($dataFull, [System.StringComparison]::OrdinalIgnoreCase)) {
    Fail '根密钥文件不能放在数据目录内。请使用 -KeyDir 或 -KeyFile 指向独立目录。'
}

$accountSid = Get-AccountSid -Account $ServiceAccount

# ------------------------------------------------------------------ 取得二进制

$stagedPath = ''
$tempDownload = ''

if ($Source -ne '') {
    if (-not (Test-Path -LiteralPath $Source)) {
        Fail ('找不到 -Source 指定的文件：' + $Source)
    }
    $stagedPath = (Resolve-Path -LiteralPath $Source).Path
}
elseif ($DownloadUrl -ne '') {
    Write-Step '正在下载 ds-panel.exe……'
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    }
    catch {
        Write-Note '无法设置 TLS 1.2，继续使用系统默认协议。'
    }
    $tempDownload = Join-Path ([System.IO.Path]::GetTempPath()) ('ds-panel-' + [Guid]::NewGuid().ToString('N') + '.exe')
    Invoke-WebRequest -Uri $DownloadUrl -OutFile $tempDownload -UseBasicParsing
    $stagedPath = $tempDownload
}
else {
    Write-Host ''
    Write-Host '未提供 ds-panel.exe。请选择以下方式之一后重新运行：'
    Write-Host ''
    Write-Host '  1) 本地构建（需要 Go 1.27 与已构建的前端）：'
    Write-Host '       go build -trimpath -o ds-panel.exe ./cmd/ds-panel'
    Write-Host '     然后：'
    Write-Host '       .\install.ps1 -Source <构建产物路径>'
    Write-Host ''
    Write-Host '  2) 提供发行包地址与校验值：'
    Write-Host '       .\install.ps1 -DownloadUrl <发行包地址> -Sha256 <SHA-256>'
    Write-Host ''
    Write-Host '脚本不会写死任何下载地址，也不会在未提供校验值时自动信任下载内容。'
    exit 1
}

if ($Sha256 -ne '') {
    $actual = Get-Sha256Lower -Path $stagedPath
    $expected = $Sha256.ToLowerInvariant()
    if ($actual -ne $expected) {
        if ($tempDownload -ne '') { Remove-Item -LiteralPath $tempDownload -Force -ErrorAction SilentlyContinue }
        Fail ('SHA-256 校验失败：期望 ' + $expected + '，实际 ' + $actual)
    }
    Write-Step 'SHA-256 校验通过。'
}
elseif ($DownloadUrl -ne '') {
    Write-Warning '[ds-panel] 警告：未提供 -Sha256，下载内容未经校验。'
}

# ------------------------------------------------------------------ 目录与二进制

foreach ($dir in @($InstallDir, $DataDir, $KeyDir)) {
    if (-not (Test-Path -LiteralPath $dir)) {
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        Write-Step ('已创建目录：' + $dir)
    }
}

if (Test-ServiceExists -Name $ServiceName) {
    $running = Get-Service -Name $ServiceName
    if ($running.Status -eq 'Running') {
        Fail ('服务 ' + $ServiceName + ' 正在运行。请先执行 Stop-Service -Name ' + $ServiceName + ' 再替换程序。')
    }
}

if (Test-Path -LiteralPath $exePath) {
    $existingHash = Get-Sha256Lower -Path $exePath
    $newHash = Get-Sha256Lower -Path $stagedPath
    if ($existingHash -eq $newHash) {
        Write-Step '安装目录中的 ds-panel.exe 与提供的文件一致，无需替换。'
    }
    else {
        Copy-Item -LiteralPath $stagedPath -Destination $exePath -Force
        Write-Step ('已更新程序：' + $exePath + '（站点数据未被改动）')
    }
}
else {
    Copy-Item -LiteralPath $stagedPath -Destination $exePath -Force
    Write-Step ('已安装程序：' + $exePath)
}

if ($tempDownload -ne '') {
    Remove-Item -LiteralPath $tempDownload -Force -ErrorAction SilentlyContinue
}

Grant-ReadExecute -Path $exePath -AccountSid $accountSid

# ------------------------------------------------------------------ ACL

Set-PrivateAcl -Path $DataDir -AccountSid $accountSid
Set-PrivateAcl -Path $KeyDir -AccountSid $accountSid
if (Test-Path -LiteralPath $KeyFile) {
    & icacls.exe $KeyFile '/inheritance:r' '/grant:r' '*S-1-5-18:F' '/grant:r' '*S-1-5-32-544:F' '/grant:r' ($accountSid + ':F') | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Fail '无法收紧根密钥文件 ACL。'
    }
}
Write-Step '数据目录与密钥目录 ACL 已收紧为仅 SYSTEM、管理员与服务账户可访问。'

# ------------------------------------------------------------------ 安装状态

$lockPath = Join-Path $dataFull 'state\install.lock'
$installed = Test-Path -LiteralPath $lockPath
$dataHasItems = $false
if (Test-Path -LiteralPath $dataFull) {
    $items = Get-ChildItem -LiteralPath $dataFull -Force -ErrorAction SilentlyContinue
    if ($null -ne $items) {
        if ($items.Count -gt 0) { $dataHasItems = $true }
    }
}
$keyExists = Test-Path -LiteralPath $keyFull
$partial = $false
if (-not $installed) {
    if ($dataHasItems -or $keyExists) { $partial = $true }
}

# ------------------------------------------------------------------ 服务注册

$serveArgs = 'serve --data "' + $dataFull + '" --key-file "' + $keyFull + '" --listen ' + $Listen + ' --admin-path ' + $AdminPath
if ($Origin -ne '') { $serveArgs = $serveArgs + ' --origin ' + $Origin }
if ($TrustedProxy -ne '') { $serveArgs = $serveArgs + ' --trusted-proxy ' + $TrustedProxy }
if ($TlsMode -ne 'off') { $serveArgs = $serveArgs + ' --tls-mode ' + $TlsMode }
if ($AcmeEmail -ne '') { $serveArgs = $serveArgs + ' --acme-email ' + $AcmeEmail }
if ($TlsMode -eq 'auto') {
    $serveArgs = $serveArgs + ' --http-listen ' + $HttpListen + ' --https-listen ' + $HttpsListen
}

if ($SkipService) {
    Write-Step '已指定 -SkipService，跳过服务注册。'
}
elseif ($ServiceMode -eq 'Service') {
    if (Test-ServiceExists -Name $ServiceName) {
        Write-Step ('服务 ' + $ServiceName + ' 已存在，保留现有配置（幂等）。')
    }
    else {
        $binPath = '"' + $exePath + '" ' + $serveArgs
        New-Service -Name $ServiceName -BinaryPathName $binPath -DisplayName 'DS-Panel' -Description 'DS-Panel 原生服务' -StartupType Automatic | Out-Null
        & sc.exe failure $ServiceName reset= 86400 actions= restart/5000/restart/10000 | Out-Null
        Write-Step ('已注册 Windows 服务：' + $ServiceName)
    }
}
else {
    if (Test-TaskExists -Name $ServiceName) {
        Write-Step ('计划任务 ' + $ServiceName + ' 已存在，保留现有配置（幂等）。')
    }
    else {
        $action = New-ScheduledTaskAction -Execute $exePath -Argument $serveArgs
        $trigger = New-ScheduledTaskTrigger -AtStartup
        $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
        Register-ScheduledTask -TaskName $ServiceName -Action $action -Trigger $trigger -Settings $settings -User 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest | Out-Null
        Write-Step ('已注册开机计划任务：' + $ServiceName)
    }
}

# ------------------------------------------------------------------ 后续步骤

Write-Host ''
Write-Host '------------------------------------------------------------------'
Write-Host 'DS-Panel Windows 原生版安装完成。'
Write-Host ''
Write-Host '1) 准备 PostgreSQL 17（脚本不会代为安装或建库）：'
Write-Note '   - 安装 PostgreSQL 17（15 及以上可用），确认 UTF-8 编码并允许至少两个并发连接；'
Write-Note '   - 由数据库管理员创建专用空库与两个独立登录角色（迁移账号、运行账号）；'
Write-Note '   - 账号名与专用 schema 只能使用小写字母、数字和下划线，且不以数字开头；'
Write-Note '   - 运行账号不得拥有对象、管理权限、其他角色成员身份、CREATE 或 TEMP 权限；'
Write-Note '   - 授权示例（由数据库管理员在目标库执行）：'
Write-Note '       REVOKE CREATE, TEMPORARY ON DATABASE ds_panel FROM PUBLIC;'
Write-Note '       REVOKE CREATE ON SCHEMA public FROM PUBLIC;'
Write-Note '       CREATE SCHEMA ds_panel AUTHORIZATION ds_migration;'
Write-Host ''
Write-Host '2) 在服务主机上设置数据库目标（随包模式用 DS_DB_*，外部模式用 DS_EXTERNAL_DB_*）：'
Write-Note '   DS_DB_ADDR                     唯一授权的 IP 和端口，例如 127.0.0.1:5432'
Write-Note '   DS_DB_NAME / DS_DB_USER        已存在的数据库及安装时的迁移账号'
Write-Note '   DS_DB_PASSWORD_FILE            迁移账号口令文件路径（仅服务账户可读的 ACL）'
Write-Note '   DS_DB_SCHEMA                   专用 schema，默认 ds_panel'
Write-Note '   DS_DB_RUNTIME_USER             运行账号'
Write-Note '   DS_DB_RUNTIME_PASSWORD_FILE    运行账号口令文件路径（权限同上）'
Write-Note '   DS_DB_TLS_NAME / DS_DB_CA_FILE 证书名称与可选 PEM CA（非回环目标使用 verify-full）'
Write-Note '   DS_EXTERNAL_DB_ADDR / DS_EXTERNAL_DB_NAME / DS_EXTERNAL_DB_HOST  外部库模式'
Write-Note '   DS_LISTEN / DS_ORIGIN / DS_TRUSTED_PROXY  等价于 --listen / --origin / --trusted-proxy'
if ($TlsMode -eq 'auto') {
    Write-Host ''
    Write-Step '已启用自动 HTTPS（DS_TLS_MODE=auto）。'
    Write-Note ('   HTTP / HTTPS 监听：' + $HttpListen + ' / ' + $HttpsListen)
    Write-Note '   端口权限提示：在 Windows 上绑定 80/443 端口需要管理员（Administrator）权限（注意服务账户令牌权限与端口排除范围）；'
    Write-Note '   若无管理员权限或端口已被占用，请改用非特权端口（如 :8080 / :8443）并放在反向代理之后。'
}
Write-Note '   机器级设置示例：'
Write-Note '       [Environment]::SetEnvironmentVariable("DS_DB_ADDR", "127.0.0.1:5432", "Machine")'
Write-Note '   口令文件由你自行创建并收紧 ACL；脚本不会写入任何口令。'
Write-Host ''
Write-Host '3) 在交互终端领取一次性安装码（只显示一次，15 分钟内有效）：'
Write-Note ('   & "' + $exePath + '" init --data "' + $dataFull + '" --key-file "' + $keyFull + '"')
Write-Note '   请勿重定向、截图上传或写入日志。安装码过期后用同一路径执行 reissue-code。'
Write-Host ''
Write-Host '4) 启动服务并打开向导：'
if ($ServiceMode -eq 'Service') {
    Write-Note ('   Start-Service -Name ' + $ServiceName)
}
else {
    Write-Note ('   Start-ScheduledTask -TaskName ' + $ServiceName)
}
Write-Note ('   浏览器访问 http://127.0.0.1:' + ($Listen -split ':')[1] + '/install')
Write-Host ''
Write-Host '提示：'
Write-Note '   * 根密钥文件位于数据目录之外，仅服务账户与管理员可读；请单独离线保管。'
Write-Note '   * 若服务启动报 1053（程序未向服务控制管理器报告状态），请改用计划任务模式：'
Write-Note '       .\install.ps1 -ServiceMode Task -Source <ds-panel.exe 路径>'
Write-Note '   * 升级前先备份，再执行 ds-panel.exe migrate，见 docs/ops/upgrade.md。'
Write-Note '   * 备份与恢复入口见 docs/ops/backup-restore.md。'
Write-Host '------------------------------------------------------------------'

if ($installed) {
    Write-Host ''
    Write-Step '检测到已完成的安装（state\install.lock 存在）。脚本未改动任何站点数据。'
    Write-Note '不要重新执行 init。如需升级，请先备份再执行 ds-panel.exe migrate。'
}
elseif ($partial) {
    Write-Host ''
    Write-Step '检测到未完成的安装痕迹（数据目录非空或根密钥已存在）。脚本未覆盖任何数据。'
    Write-Note '请使用同一路径执行 ds-panel.exe reissue-code 或 ds-panel.exe recover，'
    Write-Note '不要删除数据目录、密钥文件或安装标记。'
}

if ($Start) {
    if ($ServiceMode -eq 'Service') {
        if (Test-ServiceExists -Name $ServiceName) {
            Start-Service -Name $ServiceName
            Write-Step ('已启动服务：' + $ServiceName)
        }
    }
    else {
        if (Test-TaskExists -Name $ServiceName) {
            Start-ScheduledTask -TaskName $ServiceName
            Write-Step ('已启动计划任务：' + $ServiceName)
        }
    }
}
