<#
  Installs Tornado on a real Windows desktop, opens its windows and takes screenshots,
  for a hands-on check (runs on GitHub's Windows machines). Screenshots go to
  dist\ui-check\ and, base64-encoded between markers, into the log.
  Usage (after scripts\build.ps1):  scripts\win-ui-check.ps1
#>
$ErrorActionPreference = "Continue"
$Root = Split-Path -Parent $PSScriptRoot
$Out = Join-Path $Root "dist\ui-check"
New-Item -ItemType Directory -Force $Out | Out-Null
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$Api = "http://127.0.0.1:47321"
$Ext = @{ "X-Tornado-Ext" = "1" }

function Shot($name, $wait = 2) {
  Start-Sleep $wait
  $b = [System.Windows.Forms.SystemInformation]::VirtualScreen
  $bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($b.Left, $b.Top, 0, 0, $bmp.Size)
  $jpg = [System.Drawing.Imaging.ImageCodecInfo]::GetImageEncoders() | Where-Object { $_.MimeType -eq "image/jpeg" }
  $p = New-Object System.Drawing.Imaging.EncoderParameters 1
  $p.Param[0] = New-Object System.Drawing.Imaging.EncoderParameter ([System.Drawing.Imaging.Encoder]::Quality), 70L
  $f = Join-Path $Out "$name.jpg"
  $bmp.Save($f, $jpg, $p); $g.Dispose(); $bmp.Dispose()
  $s = [Convert]::ToBase64String([IO.File]::ReadAllBytes($f))
  Write-Host "=====SHOT $name BEGIN"
  for ($i = 0; $i -lt $s.Length; $i += 4000) { Write-Host $s.Substring($i, [Math]::Min(4000, $s.Length - $i)) }
  Write-Host "=====SHOT $name END"
}
function Post($path, $body) {
  try { (Invoke-WebRequest -UseBasicParsing -Method Post -Headers $Ext -ContentType "application/json" -Body $body "$Api$path").Content }
  catch { "POST $path failed: $_" }
}

Write-Host "screen: $([System.Windows.Forms.SystemInformation]::VirtualScreen)"
$srv = Start-Process python -ArgumentList "`"$Root\scripts\ui-check-server.py`"" -PassThru -WindowStyle Hidden

# 1. the installer's own window
$setup = Get-ChildItem "$Root\dist\Tornado-Setup-*.exe" | Select-Object -First 1
$p = Start-Process $setup.FullName -PassThru
Shot "0-installer" 6
Stop-Process $p -Force -ErrorAction SilentlyContinue

# 2. a real install (the same path auto-update uses), which starts Tornado
# (not -Wait: PowerShell would also wait for the Tornado it starts, which keeps running)
$si = Start-Process $setup.FullName -ArgumentList "--silent" -PassThru
$si.WaitForExit(120000) | Out-Null
$ok = $false
for ($i = 0; $i -lt 30; $i++) {
  try { Invoke-WebRequest -UseBasicParsing -Headers $Ext "$Api/ping" | Out-Null; $ok = $true; break } catch { Start-Sleep 1 }
}
Write-Host "app answering after install: $ok"
Get-ChildItem "$env:LOCALAPPDATA\Programs\Tornado" | Format-Table Name, Length
Invoke-WebRequest -UseBasicParsing -Headers $Ext "$Api/show" | Out-Null
Shot "1-main-window" 4
Post "/add" '{"url":"http://127.0.0.1:8765/Big%20Installer.exe","referrer":"http://127.0.0.1:8765/"}'
Shot "2-new-download-from-browser" 3
# click "Change..." in that dialog: the folder picker must open in front of it
Add-Type @"
using System; using System.Runtime.InteropServices;
public static class Mouse {
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint f, uint x, uint y, uint d, UIntPtr e);
  public static void Click(int x, int y) { SetCursorPos(x, y); mouse_event(2, 0, 0, 0, UIntPtr.Zero); mouse_event(4, 0, 0, 0, UIntPtr.Zero); }
}
"@
$sc = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
[Mouse]::Click([int]($sc.Width / 2 + 206), [int]($sc.Height / 2 - 5))  # "Change..." in the centered 560x440 dialog
Shot "2b-folder-picker" 3
[System.Windows.Forms.SendKeys]::SendWait("{ESC}")
Start-Sleep 1
Post "/cli" '{"urls":["http://127.0.0.1:8765/Movie.mkv"]}'
Shot "3-download-running" 6
Post "/grab" '{"links":["http://127.0.0.1:8765/a.zip","http://127.0.0.1:8765/b.pdf","http://127.0.0.1:8765/c.mp3"],"pageUrl":"http://127.0.0.1:8765/"}'
Shot "4-grab-links" 3
$html = (Invoke-WebRequest -UseBasicParsing "$Api/").Content
$token = [regex]::Match($html, 'const TOKEN = "([^"]+)"').Groups[1].Value
try { Invoke-WebRequest -UseBasicParsing -Method Post -Headers @{ "X-Tornado-Token" = $token } -ContentType "application/json" -Body '{"view":"settings"}' "$Api/api/showMain" | Out-Null } catch { "settings: $_" }
Shot "5-settings" 2
Post "/cli" '{"urls":["http://127.0.0.1:8765/small/Report.pdf"]}'
Shot "5b-download-complete" 6
Set-ItemProperty "HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize" AppsUseLightTheme 0 -ErrorAction SilentlyContinue
Invoke-WebRequest -UseBasicParsing -Headers $Ext "$Api/show" | Out-Null
Shot "6-dark-mode" 4

# 7. cost of popups: WebView2 processes and memory, and how fast each new popup appears
Add-Type @"
using System; using System.Runtime.InteropServices; using System.Collections.Generic;
public static class Wins {
  delegate bool EnumProc(IntPtr h, IntPtr l);
  [DllImport("user32.dll")] static extern bool EnumWindows(EnumProc f, IntPtr l);
  [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
  public static int Count(uint pid) {
    int n = 0;
    EnumWindows((h, l) => { uint p; GetWindowThreadProcessId(h, out p); if (p == pid && IsWindowVisible(h)) n++; return true; }, IntPtr.Zero);
    return n;
  }
}
"@
function Mem($label) {
  $wv = @(Get-Process msedgewebview2 -ErrorAction SilentlyContinue)
  $t = @(Get-Process Tornado -ErrorAction SilentlyContinue)
  $wvp = ($wv | Measure-Object PrivateMemorySize64 -Sum).Sum / 1MB
  $wvw = ($wv | Measure-Object WorkingSet64 -Sum).Sum / 1MB
  $tp = ($t | Measure-Object PrivateMemorySize64 -Sum).Sum / 1MB
  Write-Host ("MEASURE {0}: webview2 processes={1} private={2:N0}MB working={3:N0}MB; Tornado.exe private={4:N0}MB" -f $label, $wv.Count, $wvp, $wvw, $tp)
}
$tpid = [uint32](Get-Process Tornado | Select-Object -First 1).Id
Mem "before new popups (windows open: $([Wins]::Count($tpid)))"
foreach ($i in 1..3) {
  $before = [Wins]::Count($tpid)
  $sw = [Diagnostics.Stopwatch]::StartNew()
  Post "/cli" "{`"urls`":[`"http://127.0.0.1:8765/Measure$i.iso`"]}" | Out-Null
  while ([Wins]::Count($tpid) -le $before -and $sw.ElapsedMilliseconds -lt 10000) { Start-Sleep -Milliseconds 20 }
  $shown = $sw.ElapsedMilliseconds
  Start-Sleep 3
  Write-Host "MEASURE popup $i window shown after ${shown} ms"
  Mem "after popup $i"
}
Shot "7-many-popups" 1

Post "/quit" "{}"
Start-Sleep 4
Get-Process Tornado -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "still running: $($_.Id)"; Stop-Process $_ -Force }
Stop-Process $srv -Force -ErrorAction SilentlyContinue
Write-Host "----- app log"
Get-ChildItem "$env:APPDATA\Tornado" -Filter *.log | ForEach-Object { Get-Content $_.FullName -Tail 80 }
Write-Host "----- setup log"
Get-Content (Join-Path $env:TEMP "TornadoSetup.log") -ErrorAction SilentlyContinue
