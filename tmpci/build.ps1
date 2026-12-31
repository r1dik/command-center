$ErrorActionPreference = "Continue"
$env:CGO_ENABLED = "0"
$l = "-s -w -X main.repo=someone/something -X main.apiBase=http://127.0.0.1:9099"
mkdir C:\b -Force | Out-Null
go build -trimpath -ldflags "$l -H=windowsgui" -o C:\b\new.exe .
(Get-Content main.go -Raw) -replace '"0.10.0"', '"0.10.1"' | Set-Content main.go
go build -trimpath -ldflags "$l -H=windowsgui" -o C:\b\newer.exe .
gh repo clone $env:GITHUB_REPOSITORY C:\old -- --quiet; git -C C:\old checkout --quiet v0.9.2
Push-Location C:\old; go build -trimpath -ldflags "$l" -o C:\b\old.exe .; Pop-Location
"built: $((& C:\b\new.exe version | Out-String).Trim()) $((& C:\b\newer.exe version | Out-String).Trim()) $((& C:\b\old.exe version | Out-String).Trim())"
Get-MpComputerStatus | Select-Object RealTimeProtectionEnabled, BehaviorMonitorEnabled, AntivirusSignatureLastUpdated | Format-List
& "$env:ProgramFiles\Windows Defender\MpCmdRun.exe" -Scan -ScanType 3 -File C:\b\new.exe -DisableRemediation; "scan exit $LASTEXITCODE"
