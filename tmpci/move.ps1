. .\tmpci\lib.ps1
Start-Process node "tmpci\standin.mjs" -WindowStyle Hidden
mkdir $data -Force | Out-Null; mkdir C:\helper | Out-Null; $exe = "C:\helper\ServerHelper.exe"; Copy-Item C:\b\old.exe $exe
$pass = [Security.Cryptography.ProtectedData]::Protect([Text.Encoding]::UTF8.GetBytes("right pass"), $null, 'CurrentUser')
@{ port = 8771; token = "his-old-key"; ampUrl = "http://127.0.0.1:8099"; ampUser = "me"; ampPass = [Convert]::ToBase64String($pass) } | ConvertTo-Json | Set-Content "$data\helper.json" -Encoding ascii
"0.10.0|C:\b\new.exe" | Set-Content C:\standin.txt -Encoding ascii
"== old window version, updated from the dashboard"
Start-Process $exe; "old up after $(up '0.9.2')"; Start-Sleep 4; ok "old answers" ((report).servers.Count -eq 1); consoles
Invoke-RestMethod -Method Post "http://127.0.0.1:8771/update" -Headers (hdr) | Out-Null
"new up after $(up '0.10.0' 90)"; ok "moved over" ((report).version -eq '0.10.0'); Start-Sleep 2
ok "key kept" ((cfg).token -eq 'his-old-key'); ok "AMP login kept" ((report).servers.Count -eq 1); ok "task" (kept); ok "one" (@(procs).Count -eq 1)
ok "no window left" (!(consoles | Where-Object { $_ -match 'Helper' })); ok "no page by itself" (!(page)); consoles; shot "moved"
procs | ForEach-Object { "$($_.ProcessId) parent $((Get-Process -Id $_.ParentProcessId -EA 0).Name) $($_.CommandLine)" }
"== shortcut in Startup"
$lnk = "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Startup\ServerHelper.lnk"; $s = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk); $s.TargetPath = $exe; $s.Save()
Start-Process explorer.exe "`"$lnk`""; Start-Sleep 8; ok "quiet from Startup" (!(page) -and @(procs).Count -eq 1)
$lnk2 = "$env:USERPROFILE\Desktop\Helper.lnk"; Copy-Item $lnk $lnk2; Start-Process explorer.exe "`"$lnk2`""; ok "page from another shortcut" (pageUp); closePage
"== old one running, new one opened from Downloads"
schtasks /delete /tn $task /f | Out-Null; Stop-Process -Id @(procs)[0].ProcessId -Force; mkdir C:\old2 | Out-Null; Copy-Item C:\b\old.exe C:\old2\ServerHelper.exe; Start-Process C:\old2\ServerHelper.exe; "old up $(up '0.9.2')"
mkdir C:\dl | Out-Null; Copy-Item C:\b\new.exe "C:\dl\ServerHelper (1).exe"; Start-Process "C:\dl\ServerHelper (1).exe"; "new up $(up '0.10.0')"
ok "took over" ((report).version -eq '0.10.0'); Start-Sleep 2; ok "one" (@(procs).Count -eq 1); procs | ForEach-Object CommandLine; ok "page" (pageUp)
"== icon"
closePage
Add-Type @"
using System; using System.Runtime.InteropServices;
public class T { [StructLayout(LayoutKind.Sequential)] public struct I { public int cb; public IntPtr h; public uint id; public Guid g; }
[StructLayout(LayoutKind.Sequential)] public struct R { public int l,t,r,b; }
[DllImport("shell32.dll")] static extern int Shell_NotifyIconGetRect(ref I i, out R r);
[DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
[DllImport("user32.dll")] public static extern void mouse_event(uint f, uint x, uint y, uint d, UIntPtr e);
public static void Click(int x, int y) { SetCursorPos(x, y); System.Threading.Thread.Sleep(300); mouse_event(2,0,0,0,UIntPtr.Zero); mouse_event(4,0,0,0,UIntPtr.Zero); }
public static string Rect(IntPtr h) { var i = new I(); i.cb = Marshal.SizeOf(typeof(I)); i.h = h; i.id = 1; R r; int e = Shell_NotifyIconGetRect(ref i, out r); return e + " " + r.l + "," + r.t + "," + r.r + "," + r.b; } }
"@
$w = [W]::FindWindow("CommandCenterHelper", [NullString]::Value); $r = [T]::Rect($w); "icon: $r"; ok "icon is there" ($r -like "0 *")
[W]::PostMessage($w, 0x8001, 0, 0x202) | Out-Null; ok "pressing it opens the page" (pageUp); closePage
[T]::SetCursorPos(850, 700) | Out-Null; [W]::PostMessage($w, 0x8001, 0, 0x205) | Out-Null; Start-Sleep 2; shot "menu"; ok "menu" ([W]::FindWindow("#32768", [NullString]::Value) -ne [IntPtr]::Zero)
[T]::Click(825, 685); Start-Sleep 2; shot "ask"; ok "asks before stopping" ([W]::FindWindow("#32770", "Server helper") -ne [IntPtr]::Zero)
$d = [W]::FindWindow("#32770", "Server helper"); [W]::PostMessage($d, 0x111, [IntPtr]6, 0) | Out-Null; Start-Sleep 3; ok "stopped from the icon" (@(procs).Count -eq 0 -and !(kept))
logtail
"FAILED: $bad"; exit $bad
