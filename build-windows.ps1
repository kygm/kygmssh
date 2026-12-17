# Checks, tests and builds kygmssh.exe for 64-bit Windows into the dist folder.
# Usage:  powershell -ExecutionPolicy Bypass -File .\build-windows.ps1

$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

function Invoke-Step([string] $description, [scriptblock] $command) {
    Write-Host "==> $description"
    & $command
    if ($LASTEXITCODE -ne 0) {
        Write-Host "FAILED: $description" -ForegroundColor Red
        exit 1
    }
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $defaultGoFolder = 'C:\Program Files\Go\bin'
    if (Test-Path "$defaultGoFolder\go.exe") {
        $env:Path += ";$defaultGoFolder"
    }
    else {
        Write-Host 'Go is not installed. Get it from https://go.dev/dl/ or run: winget install GoLang.Go' -ForegroundColor Red
        exit 1
    }
}

$savedSettings = @{ CGO_ENABLED = $env:CGO_ENABLED; GOOS = $env:GOOS; GOARCH = $env:GOARCH }
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'

    Invoke-Step 'Checking formatting' {
        $unformattedFiles = gofmt -l .
        if ($unformattedFiles) {
            Write-Host "Run 'gofmt -w .' to format: $unformattedFiles"
            $global:LASTEXITCODE = 1
        }
    }
    Invoke-Step 'Checking code' { go vet ./... }
    Invoke-Step 'Running tests' { go test -count=1 ./... }

    New-Item -ItemType Directory -Force dist | Out-Null
    Invoke-Step 'Building dist\kygmssh.exe' { go build -trimpath -ldflags '-s -w' -o dist\kygmssh.exe . }

    $hash = (Get-FileHash dist\kygmssh.exe -Algorithm SHA256).Hash.ToLower()
    Write-Host ''
    Write-Host 'Built dist\kygmssh.exe' -ForegroundColor Green
    Write-Host "SHA-256: $hash"
}
finally {
    foreach ($name in $savedSettings.Keys) {
        if ($null -eq $savedSettings[$name]) {
            Remove-Item "env:$name" -ErrorAction SilentlyContinue
        }
        else {
            Set-Item "env:$name" -Value $savedSettings[$name]
        }
    }
}
