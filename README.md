# Command Center

An always-on dashboard for an ultrawide monitor, for Windows. It shows PC stats, what's playing, a home server's services, Docker containers and AMP game servers, and opens a companion page when a game starts. It has an MCP server built in, so Claude can add and change panels while you watch.

It's written in Go with no third-party packages. The window is Microsoft Edge in app mode.

## Install

1. Download `CommandCenter.exe` from the latest release, put it in a folder it can stay in, and open it. Windows may warn that it isn't signed.
2. To let Claude change the dashboard, choose **Settings > Claude > Connect Claude**, then quit and reopen the Claude desktop app. To use it from Claude on the web or your phone, see below.

### Server helper (optional)

1. Put `ServerHelper.exe` in a folder on the server where it can stay, and open it. If Windows asks, allow private networks only.
2. A small window shows its address and key. Copy them into **Settings > Server** on the PC. The key travels unencrypted, so keep this on your home network or a VPN such as Tailscale.
3. For AMP game servers, press **Add an AMP login** in the same window. Use a separate AMP user without two-factor sign-in. The password is encrypted by Windows and stays on the server.

You can close that window. The helper works in the background, with an icon by the clock, which Windows may keep behind the small arrow there. It starts when you sign in to Windows on the server, and Windows' Task Scheduler brings it back within a minute if it ever closes. Nobody signed in means no helper, the same as with Docker Desktop. To see the address and key again, change the AMP login, or stop or remove the helper, open `ServerHelper.exe` again or press its icon.

It runs in your own account, without administrator rights, because Docker Desktop and the saved AMP password belong to that account. A Windows service would run in another one and could reach neither.

**Coming from a version before 0.10.0**, where the helper was a window you had to leave open: open it on the server if it's closed, then press the update button on the dashboard. The window goes away and the helper carries on by itself, with the same address, key and AMP login. If you made a shortcut to it in the Startup folder, you can delete that.

### Claude from anywhere (optional)

Claude on the web, on your phone and in other apps runs on Anthropic's computers, so it can't reach a PC at home by itself. This gives it a way in through [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel). It's off until you turn it on, and it needs Tailscale on the PC.

1. In **Settings > Claude**, press **Turn on**. The first time, Tailscale may ask you to allow it on a page of its own, and the address can take a few minutes to work.
2. In Claude, open **Customize > Connectors**, press **Add custom connector** and paste the address shown.
3. Press **Connect** there and type the code from the Settings page.

- **Who gets in:** only someone with a code from that page. It works once, for ten minutes, and there's no password. The connection can only go to claude.ai, and apart from the sign-in page nothing answers requests from outside [Anthropic's own addresses](https://platform.claude.com/docs/en/api/ip-addresses).
- **What it can do:** see what's on the dashboard, and change panels, tiles, watched services, games, colors, the background, always muted programs and Old School RuneScape goals. It can't create, set up or start game servers; that stays with Claude on the PC. The dashboard's own page isn't reachable this way.
- **Shutting it:** **Disconnect** ends one connection for good, **Turn off** shuts everyone out until you turn it on again. A connection that isn't used for 60 days ends by itself. It only works while Command Center is open.
- The address contains your PC's name in Tailscale, and like every https address it appears in public certificate lists.

## Good to know

- **Updates:** a button appears when a new release is out. It checks when it opens and every 15 minutes, or when you press **Settings > This app > Check for updates**. Nothing updates until you press it, and downloads are checked against the fingerprint GitHub publishes.
- **Now playing:** follows whichever player started last, such as Spotify or YouTube in a browser. It shows as a bar at the top, or as a large panel with seek, shuffle and repeat when the layout has one (panel type `media`).
- **Volume mixer:** a panel of type `mixer` has a slider for each program. Scroll or drag to change it, click the name to mute. **Settings > Sound** silences a program for good and takes it off the mixer. While a game page is open, **Volume** at the top shows it.
- **Up next:** a panel of type `upnext` shows new episodes and titles partway through, from a media tracker that offers `/continue-watching` and `/alerts/new-episodes`. Its key is encrypted by Windows. Press a cover to play it: if the tracker can pass things on to its own media app (`/remote/devices`) and that app is on this PC, it opens and starts the episode. Command Center remembers where the app is the first time it sees it open.
- **Background:** a still of your Wallpaper Engine wallpaper on that screen, blurred or clear, or a picture of your own. The **Background** button switches between blurred, clear and off, and **Settings > Background** has a slider for how solid the panels are. It never moves, so it costs games nothing. For animated scenes it's put together from the wallpaper's own artwork, without the effects. If it follows the wrong screen, pick another one under **Settings > Background > Picture**.
- **Color profiles:** **Settings > Games** can switch a screen to another Windows color profile while a game runs, and back when it closes. It only changes the setting in Windows, never anything in the game.
- **Processor cores:** on processors where only half the cores have the extra cache, such as the Ryzen 9 7950X3D, **Settings > Processor cores** can ask for the extra cache cores or the faster ones for each game. It shows the games you gave a page or a choice; a button shows the others that Windows, Steam, Epic, GOG and Xbox know on this PC. For any other, start it or choose its program there. It guesses which program is the game when a shop doesn't say, and shows the name so you can check. It adds a line to the list in AMD's 3D V-Cache driver, and Windows asks for permission. It never touches the game itself. It's a preference, not a fixed limit, so a game that needs more cores can still spill over. Settings shows how much of the work was on the extra cache cores in the latest session; if a choice doesn't show there, set `CPPC Dynamic Preferred Cores` to Auto or Driver in the BIOS. Go back to **Let Windows decide** to remove the line, also before you delete Command Center.
- **Background programs:** on the same processors, Command Center can ask your browser, voice chat, music and launchers to use the faster cores while a game runs, so the game has the extra cache cores to itself. **Settings > Processor cores** has the list and the switch. It's a preference in Windows for those programs only. It never opens the game, anti-cheat software or a program that isn't ticked, and it's taken back when the game or Command Center closes, also after a crash. With Game Mode on, AMD's driver often puts the faster cores to sleep during a game. Windows ignores the preference then, and waking those cores would work against the driver, so Command Center waits to see what the driver does and moves nothing if they sleep. Settings says how it went in the latest game.
- **Setup check:** **Settings > Setup check** looks for settings that quietly cost speed: memory running below its rated speed, a screen below its best refresh rate, the power plan and Game Mode. On processors where only half the cores have the extra cache it also checks Xbox Game Bar and AMD's chipset driver. A note at the top of the dashboard shows when something does. It changes nothing by itself: **Open** goes to the right page in Windows, and **Ignore** stops the note. It never looks while a game runs. It can only call a chipset driver older than the newest one known when Command Center was built, so check AMD's site now and then.
- **Taskbar:** right-click the Command Center icon and pin it to open the dashboard from there.
- **Full drives:** hover over a drive for a button that opens SpaceSniffer on it as administrator, if you have it. It shows by itself on drives that are filling up. Windows asks before it opens.
- **Games:** in **Settings > Games**, add a line like `Name | Program.exe | https://page-to-open`. When the game starts, its page takes the whole dashboard, with small stats, the music controls and a **Volume** button along the top. Untick **Open a game's page when the game starts** there to keep the dashboard as it is; the **Open** buttons, color profiles and processor cores go on working. If the page is an app on this PC, the **Open** button starts it when it isn't running. Command Center remembers which program that is the first time it sees the page answering, and can't start anything else.
- **Tiles:** the PC and server panels can each fold into one tile that shows live numbers and turns orange when a service or container is down or a drive is filling up. Press the tile and its panels open over everything but the music player. Its arrows turn round while it's open: press them again, or Esc, to shrink it. **Settings > Tiles** folds and unfolds them and says which panels go in which tile. Folding never changes your open layout: **Put back on the dashboard** brings every panel back to where it was. Each way has its own layout, so you can use **Arrange** in both, and inside an open tile too. Panels in a closed tile aren't drawn.
- **Old School RuneScape:** a panel of type `osrs` has a tab for each account that RuneLite's Account Data Exporter plugin has written a file for. It shows XP today and this week, XP an hour and time to the next level while you play, bank value and what changed, and how far your goals are. **OSRS** at the top opens it large; while a game page is open, that button shows the skill you're training. An account can have a wheel that picks what to do next: press **Spin**, watch it stop, then accept or veto what it drew. Load goals from a file under **Settings > Games**, or ask Claude to set them. It only reads the plugin's files, never the game. The bank is as it was when you last opened it, and items in Grand Exchange offers, a looting bag or group storage aren't counted as yours in the list of changes.
- **CPU or GPU bound:** while a game runs, the top of the dashboard says what holds it back. *GPU bound* means the graphics card is working nonstop. *CPU bound* means one of the game's threads is, while the card has time to spare. With a frame cap, V-Sync or a menu it says neither. It needs an NVIDIA card, and reads only the driver and the list of programs Task Manager uses, never the game. A game that isn't in Settings counts when it fills a screen, also while you use another window. A game with a frame cap that keeps a thread spinning can look CPU bound.
- **What's slowing me down:** **Programs** at the top lists what uses the most processor and memory, also while a game page is open. It reads the list Task Manager uses, only while it's open. **Close** says what you could lose and waits for a second press. Then it does what the X on the program's window does. If the program stays open, you can end it by force. The running game, games in Settings, anti-cheat software, parts of Windows and Command Center itself have no such button.
- **CPU temperature and case fans:** Windows can't read these without a driver. Command Center picks them up from LibreHardwareMonitor if its remote web server is on.
- **What Claude can do:** change panels, fold them into tiles, change watched services and games, set Old School RuneScape goals, and create, set up and start AMP servers. It can't stop, restart or delete a server, restart containers or accept a game's license, and it can't close programs or change what the setup check finds.
- **Your data:** settings are stored in `%APPDATA%\CommandCenter`, on the server too, next to a short log of when the helper started and stopped. Nothing is sent anywhere except to the addresses you add, to GitHub to check for updates, to Claude if you connect it, and to the OSRS Wiki for item prices if a goal or upgrade needs one. The Wiki is asked for the whole price list, so nothing about your accounts goes there. When you turn on Claude from anywhere, it looks up its new address with Cloudflare's 1.1.1.1 to check that it works from outside.

## Build

```
go test .
go build -ldflags "-s -w -H=windowsgui" -o CommandCenter.exe .
go build -ldflags "-s -w -H=windowsgui" -o ServerHelper.exe .
```

Releases are built by the workflow in `.github/workflows` when a release is published or a version tag is pushed. Forks update from their own releases.
