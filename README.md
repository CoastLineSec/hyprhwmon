# hyprhwmon

A hardware monitoring daemon and TUI for the Hypr ecosystem.

hyprhwmon samples CPU, memory, network, disk I/O, mounts, processes, GPUs
(NVIDIA / AMD / Intel), hwmon sensors, SMART drive health and RAPL power, and serves
them over a unix socket that any shell or script can subscribe to. A TUI is built in.

## Features

- Live monitoring: CPU (per-core), memory/swap, network and disk rates, mounts, processes
- GPU metrics for NVIDIA (nvidia-smi), AMD (amdgpu) and Intel (xe / i915): temperatures,
  utilization, VRAM, power, clocks, fans
- Full hwmon sensor enumeration and SMART drive health (via udisks2)
- CPU package power via RAPL; per-component power totals
- Demand-driven sampling: the daemon idles when no client needs data
- Unix-socket JSON protocol for shells and scripts ([PROTOCOL.md](PROTOCOL.md))
- TUI: dashboard, process manager, sensors, drives
- `doctor` subcommand: reports what this machine could additionally expose, and can apply it

## Installation

### Arch Linux

Not yet packaged. Build from source:

```sh
sudo pacman -S --needed go git
```

### Debian / Ubuntu

```sh
sudo apt install golang git
```

Building requires Go 1.26 or newer; if your release ships an older Go, install it from
[go.dev](https://go.dev/dl/).

### Fedora

```sh
sudo dnf install golang git
```

### Building

```sh
git clone https://github.com/CoastLineSec/hyprhwmon
cd hyprhwmon
make
sudo make install              # or: make install PREFIX=~/.local
```

`make install` places the binary and the systemd user unit. It does not modify system
configuration; the optional steps below are explicit.

### Optional runtime dependencies

- `udisks2` — SMART drive health (present by default on most desktop installs)
- `nvidia-utils` (nvidia-smi) — NVIDIA GPU metrics; ships with the proprietary driver
- `hwdata` — GPU name resolution from pci.ids

## Setup

1. Start the daemon:

   ```sh
   systemctl --user enable --now hyprhwmon.service
   ```

   Without systemd, start it from your compositor instead, e.g. Hyprland:
   `exec-once = hyprhwmon daemon`.

2. See what this machine can additionally expose:

   ```sh
   hyprhwmon doctor
   ```

3. CPU power monitoring: the kernel restricts RAPL energy counters to root
   (side-channel precaution). To allow reads, install the provided two-line udev rule
   (`udev/99-hyprhwmon-powercap.rules`):

   ```sh
   sudo make install-udev
   ```

4. Board sensors (chipset/VRM temperatures, fan RPMs, T_SENSOR probe headers, SATA drive
   temperatures) come from board-specific kernel modules. `doctor` detects which ones fit
   this machine; to load them, persist them to `/etc/modules-load.d/hyprhwmon.conf` and
   install the udev rule from step 3 in one step:

   ```sh
   sudo hyprhwmon doctor --apply
   ```

## Usage

```sh
hyprhwmon                        # TUI
hyprhwmon daemon                 # run the daemon in the foreground
hyprhwmon all                    # one-shot sample, no daemon required
hyprhwmon cpu --json             # per-module one-shots: cpu, memory, network, disk,
                                 #   mounts, processes, gpu, system, hardware, sensors,
                                 #   smart, power
hyprhwmon doctor [--apply]
```

TUI keys: `1-4` tabs, `j/k` move, `s` sort, `/` search, `x` terminate, `X` kill, `q` quit.

Power totals are component power (CPU package + GPUs), not wall power.

## Clients

The daemon listens on `$XDG_RUNTIME_DIR/hyprhwmon.sock`; the protocol is newline-delimited
JSON with request/response and a subscribe stream. See [PROTOCOL.md](PROTOCOL.md).
[HyprGlassShell](https://github.com/CoastLineSec/HyprGlassShell) uses hyprhwmon as its
system-stats backend.

## License

MIT © 2026 JamesFromFL / CoastLineSec
