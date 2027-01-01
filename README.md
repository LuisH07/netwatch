<p align="center">
  <img src="https://raw.githubusercontent.com/devicons/devicon/master/icons/go/go-original.svg" width="70" alt="Go" />
  &nbsp;&nbsp;
  <img src="https://raw.githubusercontent.com/devicons/devicon/master/icons/linux/linux-original.svg" width="70" alt="Linux" />
  &nbsp;&nbsp;
  <img src="https://raw.githubusercontent.com/devicons/devicon/master/icons/git/git-original.svg" width="70" alt="Git" />
</p>

<h1 align="center">NetWatch</h1>

<p align="center">
  Modern Linux CLI and TUI for Wi-Fi management and parallel network diagnostics — built in Go directly on D-Bus, Netlink, and unprivileged ICMP sockets.
</p>

<p align="center">
  <a href="https://github.com/LuisH07/netwatch/actions/workflows/ci.yaml">
    <img src="https://github.com/LuisH07/netwatch/actions/workflows/ci.yaml/badge.svg" alt="CI" />
  </a>
  <img src="https://img.shields.io/badge/Go-1.25+-00ADD8?style=for-the-badge&logo=go&logoColor=white" />
  <img src="https://img.shields.io/badge/Linux-FCC624?style=for-the-badge&logo=linux&logoColor=black" />
  <img src="https://img.shields.io/badge/License-MIT-blue?style=for-the-badge" />
</p>

---

![NetWatch](assets/demo.png)

## Overview

**NetWatch** is a fast, **Linux-only** CLI and interactive TUI designed as a daily-driver replacement for legacy tools like `nmtui` — especially tailored for modern tiling window managers and bars (**Arch Linux, Hyprland, Sway, Waybar**).

### Zero External Process Wrappers
NetWatch never spawns or parses external binaries (`nmcli`, `ping`, `ip`, `iwconfig`, `wpa_cli`). Every operation speaks directly to Linux kernel and system interfaces:

- **Wi-Fi Management:** Native D-Bus client (`godbus/v5`) talking directly to `org.freedesktop.NetworkManager` with synchronous `StateChanged` signal verification.
- **Routing & Interfaces:** Direct kernel Netlink queries (`vishvananda/netlink`) for active interface and default gateway resolution.
- **Connectivity Checks:** Parallel goroutines running unprivileged ICMP ping sockets (`udp4`, no `root` required), pure-Go DNS resolution (`net.Resolver{PreferGo: true}`), and TCP three-way handshake timing.

---

## Features

- **1-Click Saved Networks:** Automatically reconnects to saved NetworkManager profiles without re-prompting for passwords, with dedicated password-update (`p`) and profile-forget (`x`) flows.
- **Active Hardware Scanning:** Instant TUI startup from NetworkManager's cache plus on-demand hardware `RequestScan` (`r` in TUI or `--rescan` in CLI).
- **Smart Deduplication & Sorting:** Groups dual-band/mesh BSSIDs by SSID (keeping the strongest signal / best band), pins the active network at the top, and displays visual signal bars (`▂▄▆█`), band (`2.4 GHz` / `5 GHz` / `6 GHz`), and security protocol.
- **Modern Security & IPv6:** Classifies `Open`, `WEP`, `WPA/WPA2`, `WPA3 (SAE)`, `WPA2/WPA3`, and `802.1X`, creates WPA3-SAE profiles natively, and enables `ipv6.method = auto`.
- **Multi-Adapter Support:** Automatically selects the most active Wi-Fi adapter or lets you target a specific one via `--interface <iface>`.
- **Parallel Network Diagnostics:** Concurrent ICMP (gateway + TTL), DNS, and TCP latency checks with semantic exit codes (`0` healthy, `1` degraded, `2` system/config error).
- **Waybar & Scripting Ready:** Clean `--json` output on `netwatch wifi`, `netwatch wifi list`, and `netwatch check`, plus compact Catppuccin Mocha TUI layout.
- **Deterministic Test Suite & CI:** Unit and race-detector tests (`go test -race ./...`) without requiring `root`, live Wi-Fi hardware, or external network access.

---

## Installation

### Requirements
- Linux with **NetworkManager** and **D-Bus**
- Go 1.25+ *(only required when building from source)*

### Quick Install (Pre-built Release Binary)

```bash
curl -sL https://raw.githubusercontent.com/LuisH07/netwatch/main/install.sh | bash
```

### From Source

```bash
git clone https://github.com/LuisH07/netwatch.git
cd netwatch
chmod +x install.sh
./install.sh
```

---

## Usage

### Interactive TUI

```bash
netwatch menu
netwatch menu --interface wlan0
```

#### TUI Keybindings

| Scope | Key | Action |
| --- | --- | --- |
| Global | `1` / `2` / `3` or `Tab` / `Shift+Tab` | Switch tabs (`Status`, `Wi-Fi`, `Diagnóstico`) |
| Global | `q` / `Ctrl+C` | Quit |
| Status | `r` / `d` | Refresh status / Disconnect Wi-Fi |
| Wi-Fi | `↑` `↓` / `j` `k` / `/` | Navigate & fuzzy-filter networks |
| Wi-Fi | `Enter` | Connect (instant for saved networks, password prompt for new secured networks) |
| Wi-Fi | `r` | Trigger active hardware Wi-Fi rescan (`RequestScan`) |
| Wi-Fi | `p` | Update password for a saved network (or retry after auth failure) |
| Wi-Fi | `x` | Forget a saved Wi-Fi profile (with confirmation) |
| Diagnostics | `r` | Re-run network diagnostics |
| Diagnostics | `↑` `↓` / `j` `k` / `PgUp` `PgDn` | Scroll diagnostic report |

### CLI Commands

| Command | Description |
| --- | --- |
| `netwatch check` | Run parallel network diagnostics (`--dns-target`, `--tcp-target`, `--json`) |
| `netwatch wifi` | Show active Wi-Fi connection (`--interface`, `--json`) |
| `netwatch wifi list` | List deduplicated Wi-Fi networks (`--rescan`, `--json`, `--interface`) |
| `netwatch wifi connect <SSID>` | Connect to a network (uses saved profile automatically; `-p` / `--password` to update password) |
| `netwatch wifi disconnect` | Disconnect active Wi-Fi interface |
| `netwatch wifi forget <SSID>` | Delete a saved Wi-Fi profile from NetworkManager |
| `netwatch --version` | Print installed NetWatch version |

---

## Waybar / Hyprland Integration

Bind `netwatch menu` directly to your Waybar `network` module `on-click` event (example with `kitty`):

```jsonc
"network": {
  "format-wifi": "  {essid} ({signalStrength}%)",
  "format-disconnected": "󰖪  Offline",
  "tooltip-format-wifi": "{essid} • {ipaddr}/{cidr}\nClick to open NetWatch",
  "on-click": "kitty --class netwatch -T 'NetWatch' netwatch menu"
}
```

Optional Hyprland window rules for a clean centered floating window:

```ini
windowrulev2 = float, class:^(netwatch)$
windowrulev2 = size 760 520, class:^(netwatch)$
windowrulev2 = center, class:^(netwatch)$
```

You can also consume structured state in scripts or custom Waybar modules:

```bash
netwatch wifi --json
netwatch check --json
```

---

## Shell Completion

### Bash
```bash
echo "source <(netwatch completion bash)" >> ~/.bashrc
source ~/.bashrc
```

### Zsh
```bash
echo "source <(netwatch completion zsh)" >> ~/.zshrc
source ~/.zshrc
```

---

## Development & Testing

```bash
# Static analysis
go vet ./...

# Full test suite with race detector and coverage
go test -race -cover ./...

# Local optimized build
go build -ldflags="-s -w -X netwatch/cmd.version=dev" -o netwatch .
```

## Project Structure

```text
netwatch/
├── .github/workflows/
│   ├── ci.yaml              # Automated go vet + go test -race on push/PR
│   └── release.yaml         # Verified cross-compile (linux/amd64, linux/arm64) on v* tags
├── cmd/                     # Cobra CLI commands + multi-page Bubble Tea TUI
├── internal/
│   ├── network/             # Netlink interfaces/routes, unprivileged ICMP, DNS, TCP
│   └── wifi/                # Native NetworkManager D-Bus client
├── assets/
├── install.sh
├── main.go
├── AGENTS.md
└── README.md
```

## License

This project is licensed under the MIT License — see [LICENSE](LICENSE).
