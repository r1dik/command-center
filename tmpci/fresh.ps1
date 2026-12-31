. .\tmpci\lib.ps1
Start-Process node "tmpci\standin.mjs" -WindowStyle Hidden
$dir = "C:\My h" + [char]0x101 + "lp " + [char]0xe9 + [char]0x65e5; mkdir $dir | Out-Null; $exe = "$dir\ServerHelper.exe"; Copy-Item C:\b\new.exe $exe
"session: $((Get-Process -Id $PID).SessionId), admin: $(([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole('Administrators'))"
"== fresh"
Start-Process $exe
"up after $(up '0.10.0')"; ok "fresh start answers" (report)
ok "task is there" (kept); ok "page opens" (pageUp)
$p = procs; $p | ForEach-Object { "$($_.ProcessId) parent $($_.ParentProcessId) $((Get-Process -Id $_.ParentProcessId -EA 0).Name) prio $($_.Priority) $($_.CommandLine)" }
ok "one process" (@($p).Count -eq 1); ok "no console" (!(consoles | Where-Object { $_ -match 'Helper' }))
Start-Sleep 4; shot "fresh"
$key = (cfg).token
ok "told once" ((cfg).told)
"state: $(web '/api/state' | ConvertTo-Json -Compress)"
"== wrong and right AMP login"
$c = cfg; $c.ampUrl = "http://127.0.0.1:8099"; 
Stop-Process -Id @(procs)[0].ProcessId -Force; $c | ConvertTo-Json | Set-Content "$data\helper.json" -Encoding ascii
$back = up '0.10.0' 75; "back after kill: $back"; ok "comes back after a kill" ($null -ne $back)
$script:sess = $null
try { web '/api/amp' '{"user":"me","pass":"nope"}'; ok "wrong login refused" $false } catch { ok "wrong login refused" $true; "$($_.ErrorDetails)" }
web '/api/amp' '{"user":"me","pass":"right pass"}'; ok "AMP servers" ((report).servers.Count -eq 1)
"== open again"
closePage; Start-Process $exe; ok "page again" (pageUp); ok "still one" (@(procs).Count -eq 1); ok "no stale page" ([W]::FindWindow("Chrome_WidgetWin_1", "Server helper, closed") -eq [IntPtr]::Zero); closePage; Start-Process $exe; ok "page right after closing it" (pageUp); shot "page"; ok "same key" ((cfg).token -eq $key)
"== update"
"0.10.1|C:\b\newer.exe" | Set-Content C:\standin.txt -Encoding ascii
$t = Get-Date; Invoke-RestMethod -Method Post "http://127.0.0.1:8771/update" -Headers (hdr) | Out-Null
"updated after $(up '0.10.1' 90)"; ok "updated" ((report).version -eq '0.10.1')
Start-Sleep 3; procs | ForEach-Object { "$($_.ProcessId) parent $((Get-Process -Id $_.ParentProcessId -EA 0).Name) $($_.CommandLine)" }
ok "one after update" (@(procs).Count -eq 1); ok "no console after update" (!(consoles | Where-Object { $_ -match 'Helper' })); ok "login kept" ((report).servers.Count -eq 1)
$id = @(procs)[0].ProcessId; Start-Sleep 62; ok "same process a minute later" (@(procs).Count -eq 1 -and @(procs)[0].ProcessId -eq $id)
"== older copy opened doesn't take over"
mkdir C:\other | Out-Null; Copy-Item C:\b\new.exe C:\other\ServerHelper.exe; closePage; Start-Process C:\other\ServerHelper.exe; ok "page" (pageUp); ok "newer stays" ((report).version -eq '0.10.1')
"== stop"
$script:sess = $null; web '/api/stop' '{}'; Start-Sleep 3
ok "stopped" (!(report)); ok "no task" (!(kept)); ok "no process" (@(procs).Count -eq 0)
Start-Sleep 63; ok "stays stopped" (@(procs).Count -eq 0)
closePage; Start-Process $exe; "up after $(up)"; ok "opens again" ((report) -and (kept)); ok "login still there" ((report).servers.Count -eq 1)
logtail
"== remove"
pageUp | Out-Null; $script:sess = $null; web '/api/remove' '{}'; Start-Sleep 7
[W]::All() | Where-Object { $_ -match '32770' }; shot "removed"
$d = [W]::FindWindow("#32770", "Command Center"); ok "says it's gone" ($d -ne [IntPtr]::Zero); [W]::PostMessage($d, 0x10, 0, 0) | Out-Null; Start-Sleep 2
ok "removed" (!(kept) -and @(procs).Count -eq 0 -and !(Test-Path $data)); Get-ChildItem $data -EA 0 | ForEach-Object Name
"== port taken"
$l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::IPv6Any, 8771); $l.Server.DualMode = $true; $l.Start()
Start-Process $exe; Start-Sleep 35; [W]::All() | Where-Object { $_ -match '32770' }; ok "says the port is taken" ([W]::FindWindow("#32770", "Command Center") -ne [IntPtr]::Zero); shot "port"
$l.Stop(); logtail
"FAILED: $bad"; exit $bad
