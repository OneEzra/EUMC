# Video Security Lookup

A simple, friendly way to find and save security camera footage from a
[Blue Iris](https://blueirissoftware.com/) system, made for volunteers who
don't need to learn Blue Iris.

1. **Start a lookup.** Enter your name, a reason, and how serious it is
   (Just checking / Something happened / Official). This is logged.
2. **Pick a day and time** and how wide to look. An activity chart shows when
   the cameras saw motion.
3. **Scrub through the cameras.** Each camera shows a strip of snapshots;
   cameras with nothing recorded are greyed out. Open one to play, step frame
   by frame, and jump between motion alerts.
4. **Mark the moments that matter**, label them, and pick the cameras for each.
   Moments are grouped into one incident, which can be reopened later.
5. **Export.** Each moment becomes an MP4 per camera, plus snapshots and a
   `summary.html` with a timeline (one lane per camera), notes and times.
   Optionally copy the folder to a thumb drive.

Blue Iris keeps doing all recording, storage and deletion. This app only
**reads** from Blue Iris and **copies** footage out. It never changes Blue Iris
settings or files.

## Safety and privacy

- The app page only listens on `127.0.0.1`, so other devices on the network
  can't open it.
- Settings, including the Blue Iris login, are stored only on the PC
  (`%APPDATA%\VideoSecurityLookup\settings.json`). Nothing site-specific is
  in this repository.
- The app keeps its own log (`%APPDATA%\VideoSecurityLookup\app.log`, plus
  `crash.log` if it ever crashes) with exports step by step and Blue Iris's
  replies, for troubleshooting. No passwords are written to it.
  **Settings → Open log folder** opens it.
- Keep the app's black window open while using it (minimizing is fine).
  Closing it stops the app and any export in progress.
- Every lookup, search, export, keep change and cleanup is appended to
  `lookup-log.csv` in the exports folder. The log is only appended to.
- **Automatic cleanup:** video in an export folder is removed a set number of
  days after export (default 90) unless the incident is marked **Keep**.
  The summary, snapshots and log copy are kept. Cleanup only touches files the
  app exported, in folders it created, and never copies on other drives.
  It runs when the app starts and weekly through a Windows scheduled task
  (Thursday 2:00 AM, set up from Settings).

## Using it on the camera PC

1. In Blue Iris, click the gear (Settings).
   - **Web server** tab: enable it (e.g. port 81). Remote access isn't needed.
   - **Users** tab: add a user for this app, e.g. `vsl`. It doesn't need to be
     an administrator, and a password is optional (tick **No password** in this
     app's Settings if you leave it empty). Let it see all cameras.
2. Download `VideoSecurityLookup.exe` from this repository's **Releases** page
   (no GitHub login needed) and put it in a folder the camera PC's user can
   write to, such as `Documents\Video Security Lookup\`. (In-app updates
   replace the .exe in place, which Windows blocks inside Program Files.)
3. Run it. Your browser opens the app. Go to **Settings**, choose **Blue Iris**,
   enter the web address (e.g. `http://127.0.0.1:81`), the user and the password,
   press **Test connection**, then **Save**.
4. In Settings, press **Set up weekly cleanup**.
5. Make a desktop shortcut to the .exe.

## Updates

From version 0.2 the app checks this repository's Releases when it starts and once a week while running
(and any time from **Settings → Check for updates**). When a newer version is there, the
home page shows a banner with **Update now**. The app downloads the release zip,
checks it against the SHA-256 GitHub publishes for that file, swaps the .exe in
place and restarts. Settings, lookups and exports are untouched. It won't update
while an export is running. Only public release information is read; nothing
about the PC is sent.

## Trying it anywhere (demo mode)

Demo mode invents eight cameras with motion events, so you can try every
screen without Blue Iris. Exports in demo mode write placeholder text files
instead of video.

```sh
go run . -demo
```

## Building

Requires [Go](https://go.dev/dl/) 1.22 or newer.

```sh
./build.sh        # -> dist/VideoSecurityLookup.exe and the release zip
go run . -demo    # run locally in demo mode
go test ./...     # run the tests
```

To release: set `var version` in `main.go`, run `./build.sh`, then create a
GitHub release tagged `v<version>` with
`dist/VideoSecurityLookup-v<version>-windows.zip` attached (the update check
looks for exactly that name).

Command-line options: `-demo`, `-port 8765`, `-no-browser`,
`-exports <folder>`, and `cleanup` (run cleanup once and exit; used by the
scheduled task).

## Status

Version 0.2. The Blue Iris connection is written from the Blue Iris
JSON API documentation and **still needs to be checked against a real
install** (look for `verify` comments in `blueiris.go`).

Planned: synced multi-camera view, password-protected zip for sharing.
