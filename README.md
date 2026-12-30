# FENRIR WIFI

A Wi-Fi manager and own-network audit tool for Windows. It runs in the terminal and is written in Go with Bubble Tea and Lip Gloss.

```
╔════════════════════════════════════════════════════════════╗
║   WELCOME to FENRIR WIFI                                   ║
║   Wi-Fi detector · passwords · audit · connector           ║
╚════════════════════════════════════════════════════════════╝
```

## What is the app for?

FENRIR WIFI helps you see and manage the Wi-Fi around your Windows PC.

- **Find nearby Wi-Fi.** It asks Windows for a real scan each time, so you see fresh access points, not only the cached list.
- **Show saved Wi-Fi passwords.** It shows the password of networks that are already saved on this PC. Press `p` to reveal or hide them.
- **Connect like a Wi-Fi connector app.** Pick a network and connect. It can use a saved profile, connect to open networks, or ask for the password of a new WPA/WPA2/WPA3 network. You can also disconnect.
- **Audit your connection.** Shows encryption type, signal, channel, how many clients the access point reports, password strength of your saved profile, and weak open/WEP networks nearby.
- **Find devices on your local network.** Shows the router, this PC, and other devices seen in the ARP table. A subnet sweep can find more.
- **Open your router admin page.** One key opens `https://<gateway>` in your browser, where you can change Wi-Fi settings.
- **Pick a better channel.** Suggests the least busy 2.4 GHz and 5 GHz channels for your router, based on nearby access points.
- **Test your internet speed.** Press `t` on the Audit tab to measure ping, download and upload speed. It shows live numbers while it runs, then a short verdict. It uses the Cloudflare test server and about 15 MB of data (10 MB down, 5 MB up) per test.
- **Share Wi-Fi by QR code.** Press `w` on a saved network to show a QR code. Point your phone camera at the code to join the network without typing the password. The code is made inside the app and is never sent to a server.
- **Connect to a hidden network.** On the Surrounding tab, press `h`, type the hidden network name, then type the password. Leave the password empty for an open hidden network.
- **See every device on your router.** The Router tab logs in to your router admin page and lists each device with its IP, band, signal, Wi-Fi rate and online time. It also shows the router web accounts, the recent admin logins and logouts from the router user log, and the traffic counters for the 2.4 GHz and 5 GHz bands with a short live speed sample. Unnamed online devices are marked so you can check them.

## What it cannot do

- It **cannot show or recover the password of a Wi-Fi network that is not saved on this PC.** The scan data has no password in it. Windows only gives keys for profiles saved on this PC.
- It does not capture handshakes or crack passwords.
- The connector supports **Open** and **WPA/WPA2/WPA3-Personal** networks only. WEP and Enterprise networks show a message and are not connected.
- QR share works only for networks with a profile saved on this PC. It cannot make a QR code for a network that is not saved here.
- Changing your router's channel or password must be done in the router admin page (press `o` on the Audit tab), not in this app.

Use it only on Wi-Fi and routers that you own or have permission to test.

## Requirements

- Windows 10 or 11 with a Wi-Fi adapter, Wi-Fi turned on.
- Go 1.27 or newer to build from source.
- A terminal that supports 256 colors. Windows Terminal works best.

## Build and run

```sh
git clone https://github.com/MelvinXyz69/Fenrir_Wifi.git
cd Fenrir_Wifi
go build -o free_wifi_prototype.exe .
.\free_wifi_prototype.exe
```

Print one scan as text and exit (passwords stay masked):

```sh
.\free_wifi_prototype.exe -once
```

## Key bindings

### Welcome page

| Key | Action |
|---|---|
| Any key | Close the welcome page and enter the app |
| `Ctrl+C` | Quit |

### All tabs

| Key | Action |
|---|---|
| `1` | Networks tab |
| `2` | Saved Wi-Fi tab |
| `3` | Audit tab |
| `4` | Surrounding tab |
| `5` | Router tab |
| `Tab` / `Shift+Tab` | Next / previous tab |
| `r` | Scan again now |
| `q` or `Ctrl+C` | Quit |

The app also rescans on its own every 15 seconds.

### Tab 1 — Networks

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Move the selection |
| `p` | Show or hide the saved password for the selected network |
| `w` | Show a QR code to share the selected saved network |
| `s` | Sweep the local subnet for devices (only when the connected network is selected) |

### Tab 2 — Saved Wi-Fi

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Move the selection |
| `p` | Show or hide all saved passwords |
| `w` | Show a QR code to share the selected saved network |

### Tab 3 — Audit

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Scroll the audit report |
| `g` / `G` (or `Home` / `End`) | Jump to the top / bottom |
| `s` | Sweep your subnet for more devices |
| `t` | Run an internet speed test (ping, download, upload) |
| `o` | Open your router admin page (`https://<gateway>`) in the browser |

The Audit tab includes the **Internet Speed** box. Press `t` to start a test. It shows ping and jitter, then live download and upload speed, then the result: download speed, upload speed, and a verdict (FAST, GOOD, OK, SLOW). Speed bars are full at 100 Mbps. The test needs internet and runs through `speed.cloudflare.com`. If it fails, the box shows the reason; press `t` to try again.

The Audit tab also includes the **Channel Picker**. It reads nearby access points, leaves out your own access points, and suggests the least busy 2.4 GHz and 5 GHz channels. On 2.4 GHz it picks between channels 1, 6 and 11. On 5 GHz it scores standard channels and treats each 80 MHz block of four channels as one group.

### Tab 4 — Surrounding

| Key | Action |
|---|---|
| `↑`/`↓` or `j`/`k` | Move the selection |
| `Enter` | Connect to the selected access point |
| `h` | Connect to a hidden network (type its name and password) |
| `d` | Disconnect from the current Wi-Fi |
| `p` | Show or hide the saved password for the selected network |
| `w` | Show a QR code to share the selected saved network |
| `s` | Sweep local devices (only when the connected network is selected) |

What `Enter` does depends on the selected network:

- **Saved profile on this PC:** connects with that profile.
- **Open network:** connects with a temporary profile.
- **New WPA/WPA2/WPA3-Personal network:** opens a password prompt.
- **Hidden network:** shows a message to press `h` and type the name.
- **WEP or Enterprise:** shows a message that the app does not connect to it.

### Tab 5 — Router

| Key | Action |
|---|---|
| `l` | Log in to the router admin page (username, then password) |
| `r` or `Enter` | Read the device list, accounts and traffic counters again |
| `o` | Open your router admin page in the browser |
| `↑`/`↓` or `j`/`k` | Scroll the device list |

The Router tab uses the same login as the router web page (`https://<gateway>`). Press `5` while you are on Wi-Fi and the login prompt opens at once, with the PLDT ONT default user `admin` filled in. The PLDT ONT default password is `1234`. Only log in to your own router. The login stays in memory only and is never written to disk. The tab refreshes on its own every 15 seconds while it is open. It shows the router device list, the per-station radio details, the per-band traffic counters (sent = router to devices, recv = devices to router), the router web accounts (`admin`, `adminpldt`) with the password state and last login, and the recent admin logins and logouts from the router user log (time, account, terminal and IP). A default admin password gets a warning. The Router tab works with the Huawei PLDT ONT page format; other routers may need a different page path.

### Password prompt

| Key | Action |
|---|---|
| Letters and symbols | Type the password (shown as `•`) |
| `Backspace` | Delete the last character |
| `Enter` | Connect |
| `Esc` | Cancel and go back |

The password must have at least 8 characters.

### Hidden network prompt

Press `h` on the Surrounding tab. Type the network name, press `Enter`, then type the password.

| Key | Action |
|---|---|
| Letters and symbols | Type the network name or password |
| `Backspace` | Delete the last character |
| `Enter` | Go to the password step, or connect |
| `Esc` | Cancel and go back |

The network name can have at most 32 characters. Leave the password empty to connect to an open hidden network. A password must have at least 8 characters. The app builds a WLAN profile with the `nonBroadcast` flag so Windows can find the hidden network.

### Wi-Fi QR share

Press `w` on the Networks, Saved Wi-Fi, or Surrounding tab for a network saved on this PC. The QR code uses the standard `WIFI:T:WPA;S:<name>;P:<password>;;` text. Open networks use `T:nopass`. The code is drawn in the terminal with white and black blocks and a white border. Press any key to close the QR page.

## How it works

| File | Role |
|---|---|
| `main.go` | TUI, tabs, key handling, connector flow |
| `splash.go` | Orange welcome page |
| `wifi.go` | Adapter state and nearby scan parsing (`netsh wlan show networks mode=bssid`) |
| `wlan_scan.go` | Asks Windows to scan now through `wlanapi.dll` (`WlanScan`) |
| `profiles.go` | Saved profiles on this PC and their keys (`netsh wlan show profile key=clear`) |
| `connect.go` | Builds a WLAN profile XML (normal or hidden), adds it and connects |
| `qr.go` | Wi-Fi QR code: own encoder (byte mode, error correction L, versions 1–10), terminal drawing, `WIFI:` payload |
| `audit.go` | Connection audit, password strength, findings |
| `channels.go` | Channel picker for 2.4 GHz and 5 GHz |
| `speed.go` | Internet speed test: ping, download, upload |
| `lan.go` | Local IP, gateway, ARP devices, subnet sweep, open browser |
| `router.go` | Router admin login (HTTPS), device list, router accounts, admin login log, per-band traffic counters |
| `sweep.ps1` | Helper PowerShell script for the subnet sweep |

Connecting to a new network is done with our own code: the app builds a WLAN profile XML in a temp folder, adds it with `netsh wlan add profile`, connects with `netsh wlan connect`, then deletes the temp file.

## Disclaimer

This app is for your own PC and your own Wi-Fi networks. It shows passwords only for profiles already saved on this PC. Do not use it to access networks you do not own or have permission to test.
