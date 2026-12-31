# A real sign-in: an ordinary user (no administrator) signs in over Remote Desktop on this machine.
$ErrorActionPreference = "Continue"; $bad = 0
function ok($what, $good) { if ($good) { "PASS $what" } else { "FAIL $what"; $script:bad++ } }
Start-Process node "tmpci\standin.mjs" -WindowStyle Hidden
"0.10.0|C:\b\new.exe" | Set-Content C:\standin.txt -Encoding ascii
$pw = "Zq9!" + [guid]::NewGuid().ToString("N").Substring(0, 16)
New-LocalUser tester -Password (ConvertTo-SecureString $pw -AsPlainText -Force) -PasswordNeverExpires | Out-Null; Add-LocalGroupMember 'Users' tester; Add-LocalGroupMember 'Remote Desktop Users' tester
Set-ItemProperty "HKLM:\System\CurrentControlSet\Control\Terminal Server" fDenyTSConnections 0
Set-ItemProperty "HKLM:\System\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp" UserAuthentication 0
Start-Service TermService -EA 0; Start-Sleep 3
New-Item "HKCU:\Software\Microsoft\Terminal Server Client" -Force | Out-Null; Set-ItemProperty "HKCU:\Software\Microsoft\Terminal Server Client" AuthenticationLevelOverride 0
New-Item "HKLM:\SOFTWARE\Policies\Microsoft\Windows\OOBE" -Force | Out-Null; Set-ItemProperty "HKLM:\SOFTWARE\Policies\Microsoft\Windows\OOBE" DisablePrivacyExperience 1
cmdkey /generic:TERMSRV/127.0.0.2 /user:$env:COMPUTERNAME\tester /pass:$pw | Out-Null
mkdir C:\helper | Out-Null; Copy-Item C:\b\old.exe C:\helper\ServerHelper.exe; icacls C:\helper /grant "tester:(OI)(CI)F" | Out-Null
"full address:s:127.0.0.2`r`nauthentication level:i:0`r`nprompt for credentials:i:0`r`nenablecredsspsupport:i:1`r`ndesktopwidth:i:1280`r`ndesktopheight:i:800" | Set-Content C:\t.rdp
function signIn { Start-Process mstsc "/v:127.0.0.2 /w:1280 /h:800"; for ($i = 0; $i -lt 60; $i++) { Start-Sleep 1; if (Get-Process explorer -IncludeUserName -EA 0 | Where-Object UserName -like "*tester") { return "signed in after $i s" } }; "no sign-in" }
function signOut { $s = (Get-Process explorer -IncludeUserName -EA 0 | Where-Object UserName -like "*tester").SessionId; logoff $s; Start-Sleep 8 }
function helpers { Get-CimInstance Win32_Process -Filter "Name='ServerHelper.exe'" | ForEach-Object { "$($_.ProcessId) session $($_.SessionId) parent $((Get-Process -Id $_.ParentProcessId -EA 0).Name) $($_.CommandLine)" } }
function shot($n) { Add-Type -AssemblyName System.Windows.Forms, System.Drawing; $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds; $i = New-Object System.Drawing.Bitmap $b.Width, $b.Height; $g = [System.Drawing.Graphics]::FromImage($i); $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size); $m = New-Object IO.MemoryStream; $i.Save($m, [System.Drawing.Imaging.ImageFormat]::Png); "SHOT $n " + [Convert]::ToBase64String($m.ToArray()) }
signIn; quser; $data = "C:\Users\tester\AppData\Roaming\CommandCenter"; $start = "C:\Users\tester\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup"
Start-Sleep 15; Get-ChildItem C:\Users | ForEach-Object Name; mkdir $start -Force | Out-Null
$lnk = "$start\ServerHelper.lnk"; $s = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk); $s.TargetPath = "C:\helper\ServerHelper.exe"; $s.Save()
signOut; signIn; Start-Sleep 15; "== old version from the Startup folder"; helpers
$tok = (Get-Content "$data\helper.json" -Raw | ConvertFrom-Json).token; $h = @{ Authorization = "Bearer $tok" }
function ver { try { (Invoke-RestMethod "http://127.0.0.1:8771/report" -Headers $h -TimeoutSec 4).version } catch { "none" } }
ok "old one answers" ((ver) -eq "0.9.2")
Invoke-RestMethod -Method Post "http://127.0.0.1:8771/update" -Headers $h | Out-Null
for ($i = 0; $i -lt 40 -and (ver) -ne "0.10.0"; $i++) { Start-Sleep 1 }; "moved after $i s"; ok "moved over as an ordinary user" ((ver) -eq "0.10.0"); helpers
schtasks /query /tn "Command Center server helper" /fo list /v | Select-String "Run As|Status|Task To Run|Logon Mode|Next Run"
ok "task made without administrator rights" ($LASTEXITCODE -eq 0)
Start-Sleep 3; shot "moved"
"== sign out and in again, with the old shortcut still there"
signOut; ok "ends with the sign-out" ((ver) -eq "none"); Get-Content "$data\helper.log"
signIn; for ($i = 0; $i -lt 90 -and (ver) -ne "0.10.0"; $i++) { Start-Sleep 1 }; "back $i s after signing in"; ok "back after signing in" ((ver) -eq "0.10.0"); Start-Sleep 20; helpers; ok "one" (@(helpers).Count -eq 1); shot "again"
"== without the shortcut: only the task"
Remove-Item $lnk; signOut; signIn; for ($i = 0; $i -lt 90 -and (ver) -ne "0.10.0"; $i++) { Start-Sleep 1 }; "back $i s after signing in"; ok "the task alone brings it back" ((ver) -eq "0.10.0"); helpers
"== killed"
Get-Process ServerHelper | Stop-Process -Force; for ($i = 0; $i -lt 90 -and (ver) -ne "0.10.0"; $i++) { Start-Sleep 1 }; "back after $i s"; ok "back after a kill" ((ver) -eq "0.10.0")
Get-Content "$data\helper.log"; cmdkey /delete:TERMSRV/127.0.0.2 | Out-Null
"FAILED: $bad"; exit $bad
