# Pretends to be a music player, so the now playing test has something to find.
Add-Type -AssemblyName System.Runtime.WindowsRuntime, System.Drawing
[Windows.Media.Playback.MediaPlayer, Windows.Media, ContentType = WindowsRuntime] | Out-Null
[Windows.Storage.Streams.RandomAccessStreamReference, Windows.Storage.Streams, ContentType = WindowsRuntime] | Out-Null
$player = [Windows.Media.Playback.MediaPlayer]::new()
$player.CommandManager.IsEnabled = $false
$c = $player.SystemMediaTransportControls
$c.IsEnabled = $true; $c.IsPlayEnabled = $true; $c.IsPauseEnabled = $true; $c.IsNextEnabled = $true
$c.PlaybackStatus = 'Playing'
$u = $c.DisplayUpdater
$u.Type = 'Music'
$u.MusicProperties.Title = 'Test song'
$u.MusicProperties.Artist = 'Test artist'
$png = New-Object IO.MemoryStream
(New-Object Drawing.Bitmap 32, 32).Save($png, [Drawing.Imaging.ImageFormat]::Png)
$png.Position = 0
$u.Thumbnail = [Windows.Storage.Streams.RandomAccessStreamReference]::CreateFromStream([IO.WindowsRuntimeStreamExtensions]::AsRandomAccessStream($png))
$u.Update()
"player ready"
Start-Sleep 90
