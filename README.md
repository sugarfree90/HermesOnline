<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# HermesOnline

**Browser-based remote SDR transceiver server and WebRTC/WebGL2 cockpit for the [Hermes-Lite 2](https://github.com/softerhardware/Hermes-Lite2).**

![HermesOnline WebRTC/WebGL2 SDR Cockpit](docs/screen.jpg)

---

## A Personal Note Before You Dive In

This is a personal project that I built **for myself and tailored around my own station**. My sole goal was **fast, effortless remote operation straight from a web browser** over a VPN or WAN link — which is why audio and spectrum run over **WebRTC** and why the entire interface is **browser-only** (no desktop `.exe` client to install or keep in sync across machines; you can install the web app as a standalone PWA if you want a dedicated window).

If there is a feature you would like to see, feel free to open an issue or reach out — **I might add it, or I might not**, depending on free time and whether it fits how I operate. More importantly, **I strongly encourage you to fork this repository and reshape it for your own rig!** We live in the AI era, where choosing amateur-radio software no longer means settling for someone else's fixed layout — today you can pick a solid base and use AI coding agents to add, remove, or customize features around your exact hardware in an afternoon. ([`CLAUDE.md`](CLAUDE.md) and [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) are included specifically to give AI agents a clear map of the codebase and its TX safety invariants.)

> [!WARNING]
> **No Warranty & Operator Responsibility**
>
> This software is provided **"as is", without warranty of any kind**. By running HermesOnline, you do so entirely **at your own risk**. I accept **no responsibility or liability** for misuse or misconfiguration of this software, regulatory or licensing violations, unintended transmissions, RF interference, or any damage to your transceiver, power amplifier, tuner, power supply, or antennas.
>
> **I am also not responsible for protecting or securing your radio and remote station.** Built-in software watchdogs (deadman timer, SWR trip/foldback, thermal/TOT limits, bandplan locks) and password login are convenience safeguards — they are **never** a substitute for hardware-level PA/SWR/thermal protection, proper antenna switching, or proper network security (VPN, firewall rules, strong authentication). Remotely keying a radio transmitter carries real hardware and legal consequences: protecting your equipment, securing network access to your rig, and operating within the terms of your amateur-radio license remain **100% your responsibility**.

---

## My Station Hardware & Why MQTT Is Everywhere

Understanding my physical setup explains several design choices you will notice in HermesOnline:

- **Transceiver**: **Hermes-Lite 2 (HL2)** with an N2ADR filter board and Pico I2C IO board.
- **Power Amplifier**: **MicroPA50 v3** retrofitted with custom sensor readout publishing live telemetry (power, SWR, temperature, supply voltage/current, state) to **MQTT**.
- **Remote Site Automation**: The entire station sits at a remote location and is orchestrated via **MQTT**.

Because of that remote architecture, MQTT is a first-class citizen in HermesOnline:
1. **Automatic MQTT Radio Power Switching**: When nobody is using the station, the radio does not have to stay powered 24/7. HermesOnline can publish `ON` to an MQTT power relay as soon as you open the browser cockpit (or connect a CAT/TCI logger), wait for the HL2 to boot, and automatically power the radio `OFF` via MQTT after everyone disconnects for a configurable hold time (with anti-flap cooldown protection, plus zero-traffic Protocol 1 stream sleep in between).
2. **MQTT Amplifier & ATU Integration**: The server subscribes directly to MQTT JSON telemetry from the amplifier/tuner, publishes band changes and `OPERATE` / `STANDBY` / `RESET` commands back over MQTT, optionally displays peak-held PA forward power right inside the main TX meter strip, and trips an immediate **TX safety interlock** if the PA reports a fault or excessive SWR.

*(Don't use MQTT? Every MQTT feature is completely optional — HermesOnline works standalone with a bare Hermes-Lite 2, also supports HTTP Push / HTTP Poll JSON telemetry and serial/TCP `ZZ*` CAT amplifiers/tuners, and even includes a built-in software HL2 Simulator so you can run the whole stack with zero hardware attached.)*

---

## Key Features

- **Low-Bandwidth WebRTC Streaming (~150–400 kbps total)**:
  - **48 kHz Stereo Opus Audio** with adaptive jitter buffering and raw browser microphone capture (all browser voice-call processing disabled so WDSP handles TX audio cleanly).
  - **Unreliable, Unordered WebRTC `spectrum` DataChannel** (`ordered: false, maxRetransmits: 0`) carrying quantized `uint8` panadapter, waterfall, and IF passband frames over UDP — zero TCP head-of-line stalls on lossy VPN/WAN links.
  - Single WebRTC ICE UDP mux port (`50000/udp`, with optional `50000/tcp` ICE-TCP fallback).
- **Full WDSP 2.11 Signal Processing (`libwdsp.so`)**:
  - **RX1 + Independent Dual-Watch RX2**: `USB`, `LSB`, `CWU`, `CWL`, `AM`, `SAM`, `FM`, `DIGU`, `DIGL`; independent VFO A / VFO B volume sliders, `L | L+R | R` stereo routing, Master AF Gain, CTUN, RIT/XIT, band-stacking registers, and 3 quick memory slots.
  - **Noise Blankers & Denoisers**: NB, NB2, SNB, ANF, **NR1**, **NR2**, **NR3 (`RNNoise`)**, **NR4 (`libspecbleach`)**, and **NNR** (WDSP 2.11 neural voice & CW denoisers), plus 10-band RX EQ and interactive IF passband + manual multi-notch dragging.
  - **Broadcast-Grade TX Audio Chain**: Noise gate/VOX, 8-stage Phase Rotator, 10-band Pre-EQ, TX Leveler, **10-band CFC (Continuous Frequency Compressor)**, RF Speech Compressor (`0–20 dB`), **CESSB** overshoot control, protective ALC, TX monitor (`MON`), saveable per-mode TX presets, and a microphone level history inside the `MOX` button (the last few seconds of mic peaks, with the −6…0 dBFS aim marked): while you talk it shows the server's MIC meter, and with **Live** on (the default, next to the microphone picker) it also shows the level while receiving, measured in the browser. Live keeps the microphone open but sends nothing until you transmit; turn it off if a Bluetooth headset drops into its hands-free (mono) sound.
  - **PureSignal Predistortion & `AmpView`**: 4-DDC adaptive PA linearization (`PS-A` / `CAL`) with an interactive linearity (Magnitude / Gain) and unwrapped Phase (`±45°` / `±180°`) plot.
- **Smear-Free 60 FPS WebGL2 Panafall**:
  - GPU ring-buffer waterfall (`R8` texture + instant 1D LUT palette switching: *Enhanced*, *SPECTRAN*, *LinRad*, *Classic*, *Monochrome*) and linear-domain noise-floor **Auto-AGC**.
  - Sample-accurate retune tracking + per-row GPU UV frequency shifting: fast scroll-wheel VFO tuning never smears carriers diagonally.
  - Selectable waterfall width in **zoom multiplier (`1×–64×`)** or directly in **`kHz`** (`Full` down to `3 kHz`, plus custom `kHz` entry), plus optional 0–30 MHz wideband EP4 bandscope.
- **HL2 Hardware, Filter Board & Pico I2C IO Board Support**:
  - First-run wizard & *Settings → HL2 / IO* tab for the internal 5 W PA, **N2ADR filter board** / custom 7-bit J16 Open-Collector per-band relay matrix, per-band RX/TX antenna matrix (`ANT` modal with per-port TX block locks and RF1 / AltRX / PureSignal routing), live Pico I2C (`0x1D`, `0x00–0x23`) register dump, and **`ATU Auto`** (cooperating directly with the main **TUNE** button).
- **Resizable Cockpit & 12-Column WYSIWYG Amplifier / ATU Dashboard**:
  - Drag splitters between *Receive*, *Transmit*, and the *Amplifier · ATU* panel, adjust bottom dock height to expand the waterfall, or stretch the widget panel to full right-side height (`⤢`) or fullscreen.
  - Build your own station HUD in **WYSIWYG Edit Mode**: map built-in metrics, MQTT/HTTP JSON paths, or Pico I2C registers to **Big Digital Readouts**, **Analog Needle Gauges**, **Sparkline + Big Value Charts**, **Multi-Value Tables**, **Illuminated Alarm Annunciators**, or **Embedded Web Pages / Cropped Web Slices** (with drag-to-pan and wheel-zoom cropping).
- **CW Console & Digital-Mode Rig Control**:
  - FPGA hardware-timed **CWX** Morse keyer with `F1–F8` macros and a built-in live **CW Decoder**.
  - **Hamlib `rigctld` (`:4532`)** and **ExpertSDR `TCI` 1.9 (`:40001`)** servers for WSJT-X, JTDX, fldigi, N1MM+, and loggers, plus outbound serial/TCP **Kenwood/Thetis `ZZ*` CAT** for external ATUs and linear amplifiers.
- **Multi-Layer Remote TX Safety**:
  - **≤ 500 ms Deadman Switch** (continuous 150 ms browser TX heartbeats; closing the tab or losing VPN drops `MOX` within half a second), **IARU Region 1/2/3 Bandplan TX Lock**, **Open-Antenna Reflection Shutdown**, optional **Auto SWR Power Wind-Back**, configurable **TX Sequencer Delays** (`ptt_out_delay_ms`, `rf_delay_ms`, `key_up_delay_ms`), thermal/TOT limits, single-operator session lock with polite **Knock / Hand over**, and per-transmission JSONL audit logs (`/data/txlog/`).

---

## Quick Start (Docker Compose)

### Requirements
- A **Linux `x86_64` host** with Docker & Docker Compose on the same Ethernet LAN as your Hermes-Lite 2 (`network_mode: host` is used so HL2 broadcast discovery on `1024/udp` and WebRTC on `50000/udp` work without NAT translation).
- Steady-state memory footprint is **~110–150 MiB RSS** at 192 kHz.
- A modern browser (Chrome, Edge, Brave, or Firefox; desktop or tablet).

### 1. Configure & Launch

```bash
git clone https://github.com/sugarfree90/HermesOnline.git
cd HermesOnline/deploy
cp .env.example .env
```

Optionally edit `.env`:

```dotenv
# Set HERMES_SIM=true if you want to test the full UI & DSP without an HL2 connected!
HERMES_SIM=false

# Built-in HTTPS port (required by browsers for microphone TX access)
HTTPS_ADDR=0.0.0.0:8091

# Optional default MQTT broker for amplifier telemetry & radio power relay
MQTT_BROKER=tcp://127.0.0.1:1883
```

Build and start the container:

```bash
docker compose up -d --build
curl -sf http://127.0.0.1:8090/api/health
```

### 2. First Start: Protect the Station

Open `http://<station-ip>:8090/` right after the first start. A new station is **locked** and asks how it is protected: set a **shared password** (recommended), or explicitly choose **no password** for a trusted LAN / VPN. Nobody can use the radio before that choice, and the first visitor makes it. Change it later in *⚙ Settings → Access*. Prefer configuration files? `ADMIN_PASSWORD` or `AUTH_MODE` in `.env` override the browser choice (see [`deploy/DEPLOY.md`](deploy/DEPLOY.md)).

### 3. Enable HTTPS for Microphone Access (One-Time Client Step)

Browsers block microphone access (`getUserMedia`) on plain `http://` URLs other than `localhost`. HermesOnline includes a built-in HTTPS listener on port **`8091`** backed by an auto-generated local station CA:

1. Download the station CA certificate from `http://<station-ip>:8090/hermes-ca.crt`.
2. Import `hermes-ca.crt` into your computer's **Trusted Root Certification Authorities** store (or put HermesOnline behind your own Let's Encrypt reverse proxy — see [`deploy/DEPLOY.md`](deploy/DEPLOY.md)).
3. Open **`https://<station-ip>:8091/`**, sign in, and enjoy full RX/TX operation (and optional 1-click PWA desktop app installation).

### 4. Recommended Post-Install Tweaks

- **Instant startup with FFTW Wisdom** (run once; cuts startup FFT planning from ~15 s to `< 0.1 s`):
  ```bash
  docker compose stop hermes-online
  docker compose run --rm hermes-online --build-wisdom
  docker compose up -d
  ```
- **Linux UDP receive buffer** (prevents packet drops at 192 / 384 kHz sample rates):
  ```bash
  sudo sysctl -w net.core.rmem_max=8388608
  echo 'net.core.rmem_max=8388608' | sudo tee /etc/sysctl.d/90-hermes.conf
  ```
- **VPN / Firewall ports**: Allow **`8091/tcp`** (HTTPS + WebSocket `/ws/control`) and **`50000/udp`** (WebRTC Opus audio + spectrum DataChannel). If your VPN/NAT maps the server to an external IP, add it to `TLS_HOSTS` and `WEBRTC_NAT1TO1_IPS` in `.env`. Full details are in [`deploy/DEPLOY.md`](deploy/DEPLOY.md).

---

## Configuring MQTT Power & Amplifier Telemetry

All station settings live in the gear menu (**`⚙ Settings`**) and persist in `/data/config.json`:

- **MQTT Radio Power Relay** (*Settings → Radio → Radio power switch (MQTT)*):
  - Configure broker URL (defaults to `MQTT_BROKER`), topic (e.g. `shack/hl2-psu/cmnd/POWER`), `ON` / `OFF` payloads, idle hold time (`hold_on_s`), and minimum off cooldown (`min_off_s`).
  - Once configured, a **⏻ radio power button** appears in the status bar: two clicks switch the radio off (refused while transmitting), and it then stays off, also for operators who connect later, until someone switches it on again (the button, or *Switch on* in the banner). Switching on still waits for `min_off_s`; a server restart switches the radio on as at every start.
- **MQTT / HTTP Amplifier & ATU Data** (*Settings → AMP/ATU data*):
  - Choose `MQTT`, `HTTP push` (`POST /api/amp/telemetry`), or `HTTP poll`.
  - Map standard fields (`fwd_w`, `ref_w`, `swr`, `temp_c`, `voltage_v`, `current_a`, `band`, `state`, `fault_reason`) using dot-separated JSON paths (click any path in the live *Last received JSON* inspector on the right to fill it automatically), configure `OPERATE` / `STANDBY` / `RESET` command payloads, and add custom data sources for the **WYSIWYG Amplifier · ATU** panel.

---

## Building & Testing Locally from Source (Linux / WSL2)

Prerequisites: **Go 1.26+**, **Node.js 22+**, **CMake 3.20+**, a C compiler (`gcc`/`clang`), `pkg-config`, `libfftw3-dev` (double + single precision), and runtime `libopus0`.

```bash
# Build native/build/libwdsp.so, run Go tests, build web/dist, and link server/bin/hermes-online
make all

# Run Go backend tests with race detector (uses built-in HL2 Simulator; zero RF)
cd server && WDSP_WISDOM_SKIP=1 go test -p 2 ./... -race

# Run frontend unit tests (Vitest) and production bundle check
cd web && npm test && npm run build

# Run in simulator mode locally on http://localhost:8090
HERMES_SIM=true AUTH_MODE=none ./server/bin/hermes-online
```

---

## Documentation

- [`deploy/DEPLOY.md`](deploy/DEPLOY.md) — Docker Compose deployment, HTTPS CA & reverse-proxy setup, WireGuard/Tailscale WebRTC routing, FFTW wisdom, and safe dummy-load first-TX checklist.
- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — Protocol 1 timing, WDSP 2.11 RX/TX/PureSignal pipeline, WebRTC binary spectrum framing, and smear-free WebGL2 waterfall architecture.
- [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md) & [`THIRD-PARTY-LICENSES/`](THIRD-PARTY-LICENSES/) — Complete inventory of vendored libraries, runtime dependencies, license elections, and upstream credits.
- [`CLAUDE.md`](CLAUDE.md) — Concise architecture & safety guide for AI coding agents working on forks.

---

## Acknowledgments

HermesOnline builds upon the tremendous work of the open-source amateur-radio and audio-DSP communities:

- **[Hermes-Lite 2](https://github.com/softerhardware/Hermes-Lite2)** — Steve Haynal (KF7O) and contributors for the open-hardware HF transceiver and gateware documentation, and **James Ahlstrom (N2ADR)** for the N2ADR filter board, HL2 IO board ecosystem, and **[Quisk](https://github.com/jimahlstrom/quisk)**.
- **[OpenHPSDR WDSP](https://github.com/TAPR/OpenHPSDR-wdsp)** — Warren Pratt (NR0V), John Melton (G0ORX/N6LYT), and TAPR for WDSP 2.11.
- **[Thetis](https://github.com/ramdor/Thetis)** — Doug Wigley (W5WC), Richard Samphire (MW0LGE), Reidar (`ramdor`), and contributors for NR3/NR4 WDSP extensions and inspiring many panafall, antenna-matrix, PureSignal `AmpView`, and protection ergonomics.
- **[Station-Engine](https://github.com/station-engine/station-engine)** — for the Linux-portable `native/wdsp` 2.11 build tree and HL2 Protocol 1 calibration notes.
- **[RNNoise](https://github.com/xiph/rnnoise)** (Jean-Marc Valin / Xiph.Org), **[libspecbleach](https://github.com/lucianodato/libspecbleach)** (Luciano Dato), **[FFTW](https://www.fftw.org/)**, **[Opus](https://opus-codec.org/)**, **[Pion WebRTC](https://github.com/pion/webrtc)**, **[Coder WebSocket](https://github.com/coder/websocket)**, **[Eclipse Paho](https://github.com/eclipse/paho.mqtt.golang)**, **[React](https://react.dev/)**, **[Zustand](https://github.com/pmndrs/zustand)**, and **[Tailwind CSS](https://tailwindcss.com/)**.

HermesOnline is an independent amateur-radio project and is not affiliated with or endorsed by any of the projects above.

---

## License & Warranty Disclaimer

Distributed under the **GNU General Public License v2.0 or later (`GPL-2.0-or-later`)**. See [`LICENSE`](LICENSE) and [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md) for full details.

In accordance with Sections 11 and 12 of the GNU General Public License v2.0, this software is distributed **without any warranty** (without even the implied warranty of merchantability or fitness for a particular purpose). In no event shall the author be liable for any damages arising from the use, misuse, or inability to use the software, or from insufficient hardware protection or network security of a connected radio station.
