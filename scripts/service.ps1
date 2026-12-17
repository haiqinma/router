param(
    [ValidateSet("install", "uninstall", "start", "stop", "restart", "status")]
    [string]$Command = "status"
)

$ErrorActionPreference = "Stop"
$rootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$mode = if ($env:ROUTER_MODE) { $env:ROUTER_MODE } else { "cluster" }
$defaultServiceName = if ($mode -eq "gateway") { "YeyingRouter-Gateway" } elseif ($mode -in @("api", "worker")) { "YeyingRouter-$mode" } else { "YeyingRouter" }
$serviceName = if ($env:ROUTER_SERVICE_NAME) { $env:ROUTER_SERVICE_NAME } else { $defaultServiceName }
$binaryPath = if ($env:ROUTER_BINARY) { $env:ROUTER_BINARY } else { Join-Path $rootDir "build\router.exe" }
$port = if ($env:ROUTER_PORT) { $env:ROUTER_PORT } elseif ($mode -ne "gateway") { "3011" }
$portArg = if ($port) { " --port $port" } else { "" }
$configPath = if ($env:ROUTER_CONFIG) { $env:ROUTER_CONFIG } else { Join-Path $rootDir $(if ($mode -eq "gateway") { "config.gateway.yaml" } else { "config.yaml" }) }
$defaultLogDir = if ($mode -in @("api", "worker", "gateway")) { Join-Path $rootDir "logs\$mode" } else { Join-Path $rootDir "logs" }
$logDir = if ($env:ROUTER_LOG_DIR) { $env:ROUTER_LOG_DIR } else { $defaultLogDir }
function Fail([string]$Message) {
    throw $Message
}

function Require-Binary {
    if (-not (Test-Path -LiteralPath $binaryPath -PathType Leaf)) {
        Fail "Router binary not found: $binaryPath. Build with: go build -o build/router.exe ./cmd/router"
    }
}

function Get-Task {
    Get-ScheduledTask -TaskName $serviceName -ErrorAction SilentlyContinue
}

function Install-RouterTask {
    if ($mode -notin @("cluster", "api", "worker", "gateway")) {
        Fail "ROUTER_MODE must be one of cluster, api, worker, or gateway."
    }
    $hasGatewayProviderKey = $env:ROUTER_GATEWAY_UPSTREAM_API_KEY -or $env:ROUTER_GATEWAY_OPENAI_API_KEY -or $env:ROUTER_GATEWAY_GEMINI_API_KEY
    if ($mode -eq "gateway" -and (-not $env:ROUTER_GATEWAY_SHARED_TOKEN -or -not $hasGatewayProviderKey)) {
        Fail "Gateway mode requires ROUTER_GATEWAY_SHARED_TOKEN and at least one provider API key in the Windows user or machine environment."
    }
    if ($mode -eq "gateway" -and $env:ROUTER_GATEWAY_SHARED_TOKEN.Trim().Length -lt 32) {
        Fail "ROUTER_GATEWAY_SHARED_TOKEN must contain at least 32 characters."
    }
    if (-not (Test-Path -LiteralPath $configPath -PathType Leaf)) {
        Fail "Router config not found: $configPath"
    }
    Require-Binary
    New-Item -ItemType Directory -Force -Path $logDir | Out-Null
    $action = New-ScheduledTaskAction -Execute $binaryPath -Argument "--mode $mode --config `"$configPath`"$portArg --log-dir `"$logDir`"" -WorkingDirectory $rootDir
    $trigger = New-ScheduledTaskTrigger -AtLogOn
    $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
    if ($mode -eq "gateway") {
        $settings.ExecutionTimeLimit = "PT0S"
        $settings.DisallowStartIfOnBatteries = $false
        $settings.StopIfGoingOnBatteries = $false
    }
    $principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Highest
    Register-ScheduledTask -TaskName $serviceName -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Force | Out-Null
    Start-ScheduledTask -TaskName $serviceName
    Write-Output "Installed and started $serviceName."
}

function Uninstall-RouterTask {
    Stop-ScheduledTask -TaskName $serviceName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $serviceName -Confirm:$false -ErrorAction SilentlyContinue
    Write-Output "Uninstalled $serviceName."
}

switch ($Command) {
    "install" { Install-RouterTask }
    "uninstall" { Uninstall-RouterTask }
    "start" {
        if (-not (Get-Task)) { Fail "Task is not installed. Run: .\scripts\service.ps1 install" }
        Start-ScheduledTask -TaskName $serviceName
        Write-Output "Started $serviceName."
    }
    "stop" {
        Stop-ScheduledTask -TaskName $serviceName -ErrorAction SilentlyContinue
        Write-Output "Stopped $serviceName."
    }
    "restart" {
        if (-not (Get-Task)) { Fail "Task is not installed. Run: .\scripts\service.ps1 install" }
        Restart-ScheduledTask -TaskName $serviceName
        Write-Output "Restarted $serviceName."
    }
    "status" {
        $task = Get-Task
        if (-not $task) {
            Write-Output "$serviceName is not installed."
            exit 3
        }
        Get-ScheduledTaskInfo -TaskName $serviceName | Format-List
    }
}
