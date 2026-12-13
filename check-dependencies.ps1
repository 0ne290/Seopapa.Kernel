$ErrorActionPreference = 'Stop'

$allowed = @{
    'kernel/apperror' = @()
    'kernel/config' = @('kernel/apperror')
    'kernel/httpserver' = @('kernel/apperror', 'kernel/observability')
    'kernel/lifecycle' = @()
    'kernel/observability' = @()
    'kernel/operation' = @('kernel/apperror')
    'kernel/postgres' = @('kernel/apperror')
}

$kernel = 'github.com/0ne290/ArchLab.Go.Kernel/'
$backend = 'github.com/0ne290/ArchLab.Go.Backend/'
$seen = @{}
$violations = @()
foreach ($directory in @('.')) {
    Push-Location (Join-Path $PSScriptRoot $directory)
    try {
        $lines = go list -f '{{.ImportPath}}|{{join .Imports " "}}' ./...
        if ($LASTEXITCODE -ne 0) {
            throw "Не удалось получить граф пакетов $directory."
        }
    } finally {
        Pop-Location
    }

    foreach ($line in $lines) {
        $source, $imports = $line -split '\|', 2
        $name = $source.Replace($kernel, 'kernel/').Replace($backend, 'backend/')
        $seen[$name] = $true
        if (!$allowed.ContainsKey($name)) {
            $violations += "Для $name отсутствует правило зависимостей."
            continue
        }
        foreach ($import in ($imports -split ' ')) {
            if (($import.StartsWith($kernel) -or $import.StartsWith($backend)) -and
                $import.Replace($kernel, 'kernel/').Replace($backend, 'backend/') -notin $allowed[$name]) {
                $violations += "Недопустимый импорт $source -> $import."
            }
        }
    }
}
foreach ($name in $allowed.Keys) {
    if (!$seen.ContainsKey($name)) {
        $violations += "Правило зависит от отсутствующего пакета $name."
    }
}
if ($violations.Count -gt 0) {
    throw ($violations -join [Environment]::NewLine)
}
Write-Output "Границы $($seen.Count) пакетов проверены."
