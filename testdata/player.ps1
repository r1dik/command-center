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
[Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime] | Out-Null
$png = Join-Path $env:TEMP 'cover.png'
(New-Object Drawing.Bitmap 32, 32).Save($png, [Drawing.Imaging.ImageFormat]::Png)
$asTask = [WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' } | Select-Object -First 1
$task = $asTask.MakeGenericMethod([Windows.Storage.StorageFile]).Invoke($null, @([Windows.Storage.StorageFile]::GetFileFromPathAsync($png)))
$task.Wait()
$u.Thumbnail = [Windows.Storage.Streams.RandomAccessStreamReference]::CreateFromFile($task.Result)
$u.MusicProperties.AlbumTitle = 'Test album'
$u.Update()
$c.ShuffleEnabled = $true
$c.AutoRepeatMode = 'List'
$t = [Windows.Media.SystemMediaTransportControlsTimelineProperties, Windows.Media, ContentType = WindowsRuntime]::new()
$t.EndTime = $t.MaxSeekTime = [TimeSpan]::FromSeconds(200)
$t.Position = [TimeSpan]::FromSeconds(50)
$c.UpdateTimelineProperties($t)
# Listening for these is what tells Windows the buttons work.
Register-ObjectEvent $c PlaybackPositionChangeRequested -Action {} -ErrorAction SilentlyContinue | Out-Null
"player ready"
Start-Sleep 90
