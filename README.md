# ClipBridge

Share the clipboard between your Windows PCs, Android phones and tablets on the same Wi-Fi.
Text and images, in every direction, with a history on each device. No cloud, no account.

## How devices connect

One PC is the **hub**: any PC running ClipBridge is one by default. Phones, tablets and other PCs
pair with it, and anything copied on one device goes to all the others through the hub
(phone to phone, PC to PC, any mix). The hub PC needs to be on and running ClipBridge for syncing.

- **Add a phone or tablet:** scan the QR code in the hub's **Devices** tab (ClipBridge app → Settings →
  Scan QR code). A phone that's already paired can show the same QR code on its Devices screen.
- **Add another PC:** on that PC, open ClipBridge → **Devices** → **Join another PC**, find the hub, and
  enter its pairing code. That PC then syncs through the hub.
- **No code needed:** a device that connects with **Find my PC** or over Bluetooth asks the PC instead.
  ClipBridge on the PC pops up "… wants to connect" (with a Windows notification) and you choose
  **Allow** or **Deny**. Unanswered requests expire after two minutes.
- **Disconnect a device** from itself: phone Settings → **Disconnect from this PC** (or Devices →
  Disconnect this device). It forgets the PC completely, including the chosen Bluetooth PC.
- **Remove a device:** the **Remove** button on the PC's Devices tab, or on the phone's Devices
  screen. Each device has its own key, so removing one cuts it off at once without affecting the others.
  The pairing code is only used to pair; making a new one doesn't disconnect anyone.

- **PC to phone: automatic.** Copy on the PC and it's on the phone a moment later.
- **Phone to PC: one tap.** Android only lets the app on screen read the clipboard, so after
  copying on the phone you send it with:
  - the **Send clipboard** tile in Quick Settings
  - the **Send clipboard to PC** button in the ClipBridge notification or on the app's main screen
  - **Share, then Send to PC**, from any app (no copy needed)
- **History on both sides.** Every item shows the actual text or image. Search it, copy an
  old item again, send it to the other device, share it or delete it. Each side keeps the last 300 items.

## PC (Windows 10/11)

Run `ClipBridge.exe`. It opens the ClipBridge window and puts an icon in the notification area.

- **History tab:** everything copied on the PC or received from the phone. Each item has
  **Copy**, **Send to phone** and **Delete**. Use the search box and the filter list
  (from phone, copied on PC, text or images).
- **Devices tab:** every paired device with an icon for its type (PC, phone, tablet), whether it's
  online, and a Remove button. Below that: the QR code and pairing details to add devices, and
  **Join another PC instead**.
- **Settings tab:** pause syncing, choose each direction, Windows notifications for arrivals,
  start with Windows, quit.
- **Closing the window** keeps ClipBridge running. Open it again by clicking the tray icon
  (Windows key + B, then the arrow keys and Enter) or by running `ClipBridge.exe` again.
  The tray icon's menu (right-click, or Shift + F10) has Open, Pause and Quit.
- **Private copies are skipped:** password managers that mark a copy as private (KeePass,
  Bitwarden, 1Password and others) are never synced or saved.
- The first time, Windows Firewall asks about network access. Allow **private networks**.

The window is ClipBridge's own. It uses the WebView2 engine built into Windows 10 and 11, so it
shows and pins on the taskbar as ClipBridge. If WebView2 is missing (rare), the page opens in your
default browser instead. The page is served only to this PC, at `http://127.0.0.1:8766`.
Data lives in `%AppData%\clipbridge` (settings, history, `log.txt`).
Options: `-new-code` makes a new pairing code, `-port 9000` changes the port (the window then
uses that port + 1), and `-background` starts without opening the window.

## PC (Linux)

ClipBridge also runs on Linux (64-bit x86) and works the same way: History, Devices and Settings
tabs, QR pairing, multi-device sync, Wi-Fi and Bluetooth.

- **Ubuntu, Debian, Mint, Pop!_OS:** `sudo apt install ./clipbridge_0.8_amd64.deb`
- **Other distros:** unpack `clipbridge-0.8-linux-amd64.tar.gz` and run `./install.sh`
  (installs for your user, no root). `./install.sh --uninstall` removes it.

Then open **ClipBridge** from your app menu. It needs:

- **WebKitGTK 4.1** for its window (`libwebkit2gtk-4.1-0` / `webkit2gtk4.1`; GNOME desktops
  already have it).
- **xclip**, and **wl-clipboard** on KDE, Sway, Hyprland and other wlroots Wayland desktops.
  On GNOME (Wayland or X11) ClipBridge uses xclip through XWayland, because GNOME doesn't let apps
  watch the Wayland clipboard.
- **BlueZ** for Bluetooth (installed on almost every desktop). Pair the phone in your system's
  Bluetooth settings first, as on Windows.

The tray icon shows on KDE, Cinnamon, XFCE, MATE and Budgie. GNOME needs the
*AppIndicator and KStatusNotifierItem Support* extension (Ubuntu has it on by default); without
it, reopen the window from the app menu. **Start ClipBridge when you log in** adds an entry to
`~/.config/autostart`. Data lives in `~/.config/clipbridge`. Password-manager copies marked
private (KeePassXC and others) are skipped, as on Windows.

## Phone (Android 8 or newer)

1. Install `ClipBridge.apk`. Android may ask you to allow installing from your browser or file manager.
2. The app opens Settings on first run. On the PC, open the **Connect phone** tab, then on the
   phone tap **Scan QR code** and point the camera at it. That connects and turns on syncing.
   No camera handy? Tap **Find my PC on this Wi-Fi** and type the pairing code, or enter everything yourself.
3. Tap **Keep running when the screen is off** and allow it.
4. Tap **Add Send clipboard tile to Quick Settings** (Android 13+). On older phones, edit
   Quick Settings and drag the tile in.

The main screen shows the connection status, a search box, filter chips (All, From PC, Sent to PC,
Text, Images) and the history, with a **Send clipboard** button in the corner. Each item has **Copy**,
**Send to PC**, **Share** and **Delete** (with Undo). Long text has **Show all**.
The app follows the phone's light or dark mode.
If you'd rather choose what lands on the clipboard, turn off
**Put PC copies straight onto the clipboard**: PC copies then only go into the history.

## Building

- **PC:** `cd pc && GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H windowsgui" -o ClipBridge.exe .`
  Dependencies (go-webview2 for the window) are vendored in `pc/vendor`, so no download is needed. The icon is in `rsrc_windows_amd64.syso`, made by
  `python3 tools/make_icon.py`.
- **Linux:** `sh linux/build.sh` builds `dist/clipbridge_<version>_amd64.deb` and a `.tar.gz`.
  It needs Go, gcc, pkg-config, `libgtk-3-dev` and `libwebkit2gtk-4.1-dev`.
- **Android:** `gradle -p android assembleRelease`, with the Android SDK (platform 35) and JDK 17.
  It uses AndroidX, Material Components, and Google's code scanner from Play services for QR pairing
  (this needs no camera permission).
- **GitHub:** the workflow in `.github/workflows/build.yml` builds Windows, Linux and Android on every push.
- `cd pc && go test ./...` runs the PC tests, using an in-memory stand-in clipboard.

## How it works

The PC listens on port 8765 (TCP for data, UDP for **Find my PC**).

- `POST /pair`: a new device sends the pairing code, its name and its type, and gets its own token.
- `POST /clip`: a device sends text or an image. The hub puts it on its clipboard and passes it on.
- `GET /next`: each device keeps one request open, and the hub answers when there's something new.
- `GET /devices`, `POST /devices/{id}/remove`: the device list, and removing a device.
- `GET /hello`: no token needed; lets a phone find which of the PC's addresses works.

Every request after pairing carries that device's token. Nothing bounces back to the device it came from.

## Limits

- Traffic is not encrypted: it's plain HTTP on your own network, protected by the pairing code.
  Fine at home; avoid using it on public Wi-Fi.
- Both devices must be on the same network, unless you use something like Tailscale (see below).
- Copied files (as opposed to text or images) aren't synced. Size limit: 25 MB per item.

### Bluetooth

Phones and tablets can connect to the hub PC over Bluetooth instead of Wi-Fi, which is handy when
they're nearby but not on the same network (or there's no Wi-Fi at all).

1. Pair the phone with the PC in the normal Android and Windows (or Linux) Bluetooth settings.
2. On the PC, make sure **Allow Bluetooth connections** is on (ClipBridge → Settings). It shows
   whether Bluetooth is ready.
3. In the app: Settings → **Connect using** → **Bluetooth** → **Choose PC**. Android asks for the
   Nearby devices permission the first time. If the phone was already paired with ClipBridge over Wi-Fi,
   it connects straight away; otherwise the PC shows "… wants to connect" and you choose **Allow**.

Everything works the same over Bluetooth (sending, receiving, history, the Devices list). Large
images take a few seconds longer. The PC's Devices tab shows whether each device is connected
via Wi-Fi or Bluetooth. Switch back with **Connect using** → **Wi-Fi** any time.

### Different networks

Install [Tailscale](https://tailscale.com) (free) on both the PC and the phone and sign in to the
same account. Then in ClipBridge on the phone, type the PC's Tailscale address (100.x.x.x)
instead of its Wi-Fi address. **Find my PC** won't find it across networks, so type it in.
Tailscale also encrypts the traffic.

## Licence

Copyright (c) 2026 MukomanaTech. ClipBridge is released under the
[PolyForm Shield License 1.0.0](LICENSE): you're free to use it, at home or at work, and to read,
change and share the code, but not to sell it or offer anything built from it that competes with
ClipBridge.
