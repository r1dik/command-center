$ErrorActionPreference = "Continue"
$data = "$env:APPDATA\CommandCenter"; $task = "Command Center server helper"
$script:bad = 0
Add-Type -AssemblyName System.Security, System.Windows.Forms, System.Drawing
Add-Type @"
using System; using System.Text; using System.Collections.Generic; using System.Runtime.InteropServices;
public class W { delegate bool P(IntPtr h, IntPtr l);
[DllImport("user32.dll")] static extern bool EnumWindows(P p, IntPtr l);
[DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
[DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetClassName(IntPtr h, StringBuilder s, int n);
[DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
[DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
[DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
[DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr FindWindow(string c, string t);
public static List<string> All() { var o = new List<string>(); EnumWindows((h,l)=>{ if (IsWindowVisible(h)) { var a=new StringBuilder(200); var b=new StringBuilder(200); GetWindowText(h,a,200); GetClassName(h,b,200); uint p; GetWindowThreadProcessId(h, out p); o.Add(p+"|"+b+"|"+a); } return true; }, IntPtr.Zero); return o; } }
"@
function ok($what, $good) { if ($good) { "PASS $what" } else { "FAIL $what"; $script:bad++ } }
function cfg { Get-Content "$data\helper.json" -Raw | ConvertFrom-Json }
function hdr { @{ Authorization = "Bearer $((cfg).token)" } }
function report { try { Invoke-RestMethod "http://127.0.0.1:8771/report" -Headers (hdr) -TimeoutSec 4 } catch { $null } }
function up($v, $sec = 40) { $t = Get-Date; while (((Get-Date) - $t).TotalSeconds -lt $sec) { $r = report; if ($r -and (!$v -or $r.version -eq $v)) { return [math]::Round(((Get-Date) - $t).TotalSeconds, 1) }; Start-Sleep -Milliseconds 400 }; return $null }
function procs { @(Get-CimInstance Win32_Process -Filter "Name like 'ServerHelper%.exe'") }
function kept { schtasks /query /tn $task 2>$null | Out-Null; $LASTEXITCODE -eq 0 }
function page { [W]::FindWindow("Chrome_WidgetWin_1", "Server helper") -ne [IntPtr]::Zero }
function pageUp($sec = 25) { for ($i = 0; $i -lt $sec * 2; $i++) { if (page) { return $true }; Start-Sleep -Milliseconds 500 }; $false }
function closePage { $h = [W]::FindWindow("Chrome_WidgetWin_1", "Server helper"); if ($h -ne [IntPtr]::Zero) { [W]::PostMessage($h, 0x10, 0, 0) | Out-Null; Start-Sleep 2 } }
function consoles { @([W]::All() | Where-Object { $_ -match "ConsoleWindowClass|CASCADIA" }) }
function shot($n) { $b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds; $i = New-Object System.Drawing.Bitmap $b.Width, $b.Height; $g = [System.Drawing.Graphics]::FromImage($i); $g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size); $m = New-Object IO.MemoryStream; $i.Save($m, [System.Drawing.Imaging.ImageFormat]::Png); "SHOT $n " + [Convert]::ToBase64String($m.ToArray()) }
function web($path, $body) {
  if (!$script:sess) { $u = Invoke-RestMethod -Method Post "http://127.0.0.1:8771/local/page" -Headers (hdr); $script:base = ([uri]$u).GetLeftPart("Authority"); Invoke-WebRequest $u -SessionVariable s -UseBasicParsing | Out-Null; $script:sess = $s }
  if ($null -eq $body) { return Invoke-RestMethod "$base$path" -WebSession $sess }
  Invoke-WebRequest -Method Post "$base$path" -WebSession $sess -Headers @{ Origin = $base } -Body $body -UseBasicParsing | Out-Null
}
function logtail { "--- log"; Get-Content "$data\helper.log" -ErrorAction SilentlyContinue; "---" }
