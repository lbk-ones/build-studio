$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$target = $env:BUILD_STUDIO_UPDATE_TARGET
$staged = $env:BUILD_STUDIO_UPDATE_STAGED
$digest = $env:BUILD_STUDIO_UPDATE_SHA256
$backup = "$staged.previous"
$workingDirectory = [Environment]::CurrentDirectory
$ready = $false
$parentExited = $false
$newProcessStarted = $false
$removeStaging = $false

function Assert-PackageHash {
    $sha256 = [Security.Cryptography.SHA256]::Create()
    try {
        $file = [IO.File]::OpenRead($staged)
        try {
            $actual = [BitConverter]::ToString($sha256.ComputeHash($file)).Replace('-', '')
        } finally {
            $file.Dispose()
        }
    } finally {
        $sha256.Dispose()
    }
    if ($actual -ne $digest) {
        throw '更新包的 SHA-256 校验失败，请重新下载。'
    }
}

function Start-BuildStudio {
    $options = [Diagnostics.ProcessStartInfo]::new($target)
    $options.UseShellExecute = $false
    $options.WorkingDirectory = $workingDirectory
    $options.EnvironmentVariables.Remove('BUILD_STUDIO_UPDATE_TARGET')
    $options.EnvironmentVariables.Remove('BUILD_STUDIO_UPDATE_STAGED')
    $options.EnvironmentVariables.Remove('BUILD_STUDIO_UPDATE_SHA256')
    $options.EnvironmentVariables.Remove('BUILD_STUDIO_UPDATE_PARENT')
    [Diagnostics.Process]::Start($options)
}

try {
    Add-Type -AssemblyName System.Windows.Forms
    $oldProcess = [Diagnostics.Process]::GetProcessById([int]$env:BUILD_STUDIO_UPDATE_PARENT)
    # Hold the actual process handle before acknowledging the handoff.
    $null = $oldProcess.Handle
    Assert-PackageHash
    [Console]::WriteLine('ready')
    $ready = $true

    if (-not $oldProcess.WaitForExit(60000)) {
        throw '等待 Build Studio 退出超时，请关闭程序后重新尝试更新。'
    }
    $parentExited = $true
    Assert-PackageHash

    # Retry briefly if Windows or antivirus still holds the file after exit.
    for ($attempt = 1; ; $attempt++) {
        try {
            [IO.File]::Replace($staged, $target, $backup)
            break
        } catch {
            if ($attempt -ge 20 -or [IO.File]::Exists($backup) -or -not [IO.File]::Exists($target)) {
                throw
            }
            [Threading.Thread]::Sleep(250)
        }
    }

    $newProcess = Start-BuildStudio
    $newProcessStarted = $true
    $removeStaging = $true
    # Startup can migrate the database. From here on, never relaunch the old binary.
    $startup = [Diagnostics.Stopwatch]::StartNew()
    while ($startup.Elapsed.TotalSeconds -lt 30) {
        $newProcess.Refresh()
        if ($newProcess.HasExited) {
            throw "新版进程启动后退出（退出码 $($newProcess.ExitCode)）。"
        }
        if ($newProcess.MainWindowHandle -ne [IntPtr]::Zero) {
            return
        }
        [Threading.Thread]::Sleep(200)
    }
    throw '新版进程已启动，但等待主窗口超时。'
} catch {
    $message = $_.Exception.Message
    if (-not $ready) {
        [Console]::WriteLine("error $message")
        exit 1
    }

    if ($newProcessStarted) {
        $message += "`n`n已安装的新版位于 $target"
    } elseif ($parentExited) {
        try {
            if ([IO.File]::Exists($backup)) {
                if ([IO.File]::Exists($target)) {
                    [IO.File]::Replace($backup, $target, [NullString]::Value)
                } else {
                    [IO.File]::Move($backup, $target)
                }
            }
            $null = Start-BuildStudio
            $removeStaging = $true
            $message += "`n`n已重新打开更新前的版本。"
        } catch {
            $message += "`n`n恢复原版本失败：$($_.Exception.Message)"
            if ([IO.File]::Exists($backup)) {
                $message += "`n原程序备份位于 $backup"
            }
        }
    }

    [void][Windows.Forms.MessageBox]::Show($message, 'Build Studio 更新', 'OK', 'Error')
    exit 1
} finally {
    if ($removeStaging) {
        try {
            [IO.File]::Delete($staged)
            [IO.File]::Delete($backup)
            [IO.Directory]::Delete([IO.Path]::GetDirectoryName($staged))
        } catch {
            # File locks can delay cleanup and do not affect the installed app.
        }
    }
}
