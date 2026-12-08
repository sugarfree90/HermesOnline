<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# HermesOnline System Architecture

---

## 1. Design Goal

OpenHPSDR Protocol 1 streams raw uncompressed IQ samples over UDP: even a single Hermes-Lite 2 receiver at 192 kSPS generates ~1,500 UDP packets/s (~12.6 Mbps) plus continuous RX-paced TX packets (`EP2`) carrying interleaved control-and-status (`C&C`) registers. That works well on a local Ethernet switch, but packet jitter and bandwidth limits over a VPN or WAN link degrade raw Protocol 1 audio and timing.

**HermesOnline** places a lightweight Go + WDSP 2.11 server on the local LAN next to the Hermes-Lite 2, performing all real-time DSP locally and streaming only low-latency **WebRTC Opus audio**, quantized **`uint8` spectrum frames over an unreliable WebRTC DataChannel**, and **JSON control/telemetry over WebSocket** to the browser (~150–400 kbps total).

---

## 2. High-Level Data Flow

```mermaid
flowchart LR
    subgraph LAN["Station LAN (Low-Latency Ethernet)"]
        HL2["Hermes-Lite 2<br/>UDP :1024 (Protocol 1)<br/>+ Pico I2C IO Board (0x1D)"]
        AMP["External PA / ATU<br/>(e.g. MicroPA50 v3 + MQTT,<br/>HTTP JSON, or ZZ-CAT)"]
        RELAY["12V Power Relay<br/>(MQTT Smart Plug / Switch)"]
        MQTT["MQTT Broker<br/>:1883"]
    end

    subgraph SRV["hermes-online Container (Go + libwdsp.so)"]
        P1["hl2: UDP RX/TX Goroutines<br/>(Lock-free rings, RX-paced TX)"]
        WDSP["dsp: Pinned OS Thread (CGo)<br/>WDSP 2.11 RXA + TXA + Dual Analyzer"]
        WD["Safety Watchdog<br/>(500ms Deadman, SWR Foldback, Temp, TOT)"]
        RTC["rtc: pion/webrtc v4<br/>ICE UDP Mux :50000"]
        API["api: HTTP/HTTPS :8090/:8091<br/>/ws/control + Embedded Web UI"]
        AMPM["amp + power + extcat<br/>MQTT Telemetry, Power Switch, Serial/TCP CAT"]
        CATS["cat: Hamlib rigctld :4532<br/>+ ExpertSDR TCI :40001"]
    end

    subgraph CLIENT["Browser Client (Desktop / Tablet PWA over LAN or VPN)"]
        WEBRTC["WebRTC Audio (Opus 48 kHz Stereo)<br/>+ Adaptive Jitter Buffer"]
        DC["WebRTC DataChannel 'spectrum'<br/>(ordered: false, maxRetransmits: 0)"]
        WS["WebSocket /ws/control<br/>(State Patches, 20 Hz Meters, 150 ms TX Heartbeat)"]
        GL["WebGL2 Ring-Buffer Waterfall<br/>Auto-AGC + Per-Row Anti-Smear Shift"]
    end

    HL2 <-->|"1032B UDP :1024"| P1
    P1 -->|"Non-blocking ring"| WDSP
    WDSP -->|"48 kHz TX IQ"| P1
    WDSP -->|"Opus Stereo RX"| RTC
    RTC -->|"Opus TX Mic"| WDSP
    WDSP -->|"Pan + WF + IF (u8)"| RTC
    AMP <-->|"Telemetry / Band / Cmds"| MQTT
    RELAY <-->|"ON / OFF"| MQTT
    MQTT <--> AMPM
    AMPM <--> WD
    P1 -->|"SWR / Temp / Clip"| WD
    WD -->|"Immediate MOX Drop"| P1
    CATS <--> API

    RTC <-->|"UDP :50000"| WEBRTC
    RTC -->|"UDP :50000"| DC
    DC --> GL
    API <-->|"HTTPS / WSS"| WS
```

### WAN / VPN Bandwidth Budget

| Stream | Raw Protocol 1 over VPN | **HermesOnline** |
| --- | ---: | ---: |
| RX Audio | 12.6–44 Mbps raw IQ | **WebRTC Opus ~32–64 kbps** |
| TX Microphone | 3.14 Mbps continuous EP2 | **WebRTC Opus ~32–48 kbps** (while keyed) |
| Panadapter + Waterfall + IF | Embedded in raw IQ | **`uint8` DataChannel ~80–300 kbps** (UDP/SCTP, no TCP head-of-line blocking) |
| Control & 20 Hz Meters | Embedded in EP2/EP6 | **JSON `/ws/control` ~10–15 kbps** |
| **Total WAN / VPN Traffic** | **15.7 – 47+ Mbps** | **~150 – 400 kbps** |

---

## 3. Hermes-Lite 2 Protocol 1 Engine (`server/internal/hl2`)

Reference specifications: [softerhardware/Hermes-Lite2](https://github.com/softerhardware/Hermes-Lite2) gateware (`dsopenhpsdr1.v`, `usopenhpsdr1.v`, `control.v`, `ad9866.v`) and [jimahlstrom/quisk](https://github.com/jimahlstrom/quisk).

- **Discovery & Lifecycle (`1024/udp`)**: 60-byte discovery broadcast/unicast (`EF FE 02 ...`), 64-byte start/stop (`EF FE 04 <flags>`), optional EP4 wideband ADC bandscope frames.
- **EP6 (HL2 → Server, 1032 B)** & **EP2 (Server → HL2, 1032 B)**:
  - Two 512-byte subframes per UDP packet (`7F 7F 7F` + 5-byte `C0..C4` control/telemetry + 504 bytes of sample payload).
  - **RX-paced TX clock**: One EP2 packet (126 TX IQ samples at 48 kHz) is transmitted for every `sample_rate / 48000` received RX samples using fractional sample credit, eliminating clock drift between the host OS and the HL2 FPGA.
  - **Immediate NCO retuning (`rxDirty`)**: Changed receiver NCO frequencies preempt the normal C&C carousel on the very next EP2 frame so scroll-wheel tuning feels instantaneous.
  - **Hybrid TX Drive Scaling**: Combines the AD9866 coarse 0.5 dB TX attenuator steps (`0..15`) with fine DSP IQ amplitude scaling so `0–100%` drive behaves smoothly down to zero output.
  - **Dual-Subframe EP6 Telemetry**: Parses both 512-byte subframes for ADC clip latches, TX FIFO fill (`ms`), HL2 PA temperature (`MCP9700`), PA current, and forward/reflected bridge power (`W = V² / bridge_volt`, smoothed SWR).
  - **Bus-2 I2C (`0x3D`)**: Communicates with an N2ADR / Pico IO board at address `0x1D` (`server/internal/station/ioboard.go`) to sync 5-byte big-endian frequency, mode, RX/TX antenna ports, RF input routing (`reg 11`), ATU handshaking (`reg 7`: `0xEE` requests RF, `0x00` complete), and live 36-byte register diagnostics (`0x00..0x23`).

---

## 4. WDSP 2.11 Pipeline (`server/internal/dsp`)

`libwdsp.so` is compiled from `native/wdsp` (WDSP 2.11) with `-DWDSP_WITH_NR3=ON -DWDSP_WITH_NR4=ON` and a 32-byte `posix_memalign` allocator (`linux_port.{h,c}`). All `fexchange0` calls run on a dedicated OS-locked thread.

### 4.1 Receiver Chain (`RX1` + Optional Independent `RX2`)
- Optional pre-filter noise blankers (`anbEXT` **NB**, `nobEXT` **NB2**).
- `SetRXAShiftFreq` (**CTUN** — click/scroll inside the visible span without moving the hardware NCO).
- Bandpass filter (`RXASetPassband` up to 5+ kHz width) with manual multi-notch FFT filtering (`RXANBPAddNotch`).
- Demodulators: `USB`, `LSB`, `CWU`, `CWL`, `AM`, `SAM` (PLL synchronous AM), `FM`, `DIGU`, `DIGL`.
- Noise reduction: **SNB**, **ANF**, **NR1** (`anr`), **NR2** (`emnr`), **NR3** (`RNNoise`), **NR4** (`libspecbleach`), and **NNR** (WDSP 2.11 neural voice/CW denoisers).
- `wcpAGC` (`OFF`, `LONG`, `SLOW`, `MED`, `FAST`, plus gain/threshold), 10-band RX EQ, independent **VFO A / VFO B volume sliders**, **L / L+R / R stereo routing**, and **Master AF Gain / Mute**.
- Built-in classic **CW Decoder** (`dsp/cwdecode.go`): single-bin Goertzel/DFT tone tracker before AGC with adaptive percentile noise/signal thresholding and WPM estimation.

### 4.2 Transmitter Chain & PureSignal (`TXA`)
- Raw 48 kHz WebRTC Opus microphone audio passes through an adaptive jitter buffer into WDSP `TXA`:
  1. Noise gate / VOX (`dexp`), resampling `48 → 96 kHz`, **Mic Gain**.
  2. 8-stage **Phase Rotator** and **10-band TX Pre-EQ**.
  3. **TX Leveler** and **10-band CFC (Continuous Frequency Compressor)** with presets (*Natural*, *DX Punch*, *Contest*, *Custom*).
  4. Mode-aware TX passband filter, **RF Speech Compressor (`0–20 dB`)**, **CESSB** overshoot control, protective **ALC**, **TUNE / 2-Tone** generator, and clean down-slew flushing on unkey (`dsp_tx_off`) so residual carrier energy never leaks into the next transmission.
- **PureSignal (`calcc` + `iqc`) & `AmpView`**:
  - Arming PureSignal switches the HL2 to 4 DDCs (DDC2 PA feedback + DDC3 TX DAC reference) and runs adaptive predistortion (`PS-A` continuous or single `CAL`).
  - `dsp_get_ps_disp` exports downsampled `GetPSDisp` magnitude/gain and unwrapped phase curves to the browser's interactive **`AmpView`** linearity & phase canvas.
- **TX Sequencer & SWR Protection (`station.go`, `watchdog.go`)**:
  - Configurable `ptt_out_delay_ms`, `rf_delay_ms`, and `key_up_delay_ms` (`0–250 ms`) protect external PA relays from hot-switching (emergency watchdog drops bypass `key_up_delay_ms`).
  - Open-antenna full-reflection trip, optional **Auto SWR Power Wind-Back** (`limit / (swr + 1)`), low-power TUNE SWR ignore threshold, PA thermal shutdown, TOT timer, IARU Region 1/2/3 bandplan TX lock, and per-session JSONL TX logging (`/data/txlog/`).

### 4.3 Smear-Free Panadapter, Waterfall & IF Spectrum
- Dual-pixel-output WDSP analyzer (`pixout 0` Panadapter, `pixout 1` Waterfall) with `1×..64×` zoom (selectable in **`×`** or **`kHz`**) plus a dedicated **IF passband analyzer** for interactive filter-edge and notch dragging.
- **Sample-accurate frequency labeling**: Every NCO change records a `centerMark` at the exact future sample offset where retuned IQ arrives from the HL2 pipeline. Frames whose FFT window spans a retune shift ≥ 1.5 pixels omit the waterfall row (`Wf = nil`, sending `FlagPan` only) and temporarily freeze analyzer averaging, while the WebGL2 fragment shader shifts historical waterfall rows horizontally by `(row.centerHz - view.centerHz) / view.spanHz`. Tuning with the scroll wheel never smears carriers diagonally.

---

## 5. Web Cockpit, Multi-Operator Handover & WYSIWYG Dashboard

- **Single Active Session with Polite Handover**: Only one browser controls the radio at a time. A second browser sees who holds the session (callsign, station name, IP) and can **Knock** (*Keep / Hand over*) or force a **Take over**.
- **Resizable Cockpit Layout**: Drag splitters between *Receive*, *Transmit*, and the *Amplifier · ATU* panel, drag the horizontal dock divider to give more vertical height to the waterfall, or stretch the widget panel to full right-column height (`⤢`) or fullscreen.
- **12-Column WYSIWYG Amplifier & ATU Panel (`amp_panel`)**:
  - Configurable data sources (*Settings → AMP/ATU data*): built-in HL2/PA/IO/ExtCAT metrics, arbitrary MQTT/HTTP JSON paths (auto-synced with `amp.custom_fields`), and live Pico I2C registers (`0..35`).
  - Resizable/draggable widgets: **Big Digital Readout**, **Analog Needle Gauge**, **Sparkline + Big Value**, **Multi-Value Table**, **Illuminated Alarm Lamps**, **Operational Controls**, or **Embedded Web Page / Cropped Web Slice** (`<iframe>` with interactive pan & zoom cropping).

---

## 6. External Integrations (MQTT, CAT, TCI, Serial/TCP `ZZ*`)

- **MQTT Amplifier Telemetry & Commands (`server/internal/amp`)**: Subscribes to JSON telemetry topics (such as a custom-instrumented **MicroPA50 v3**), publishes band changes and `OPERATE` / `STANDBY` / `RESET` commands, optionally replaces the TX S-meter with peak-held PA forward power (`power_in_meter`), and trips the station TX interlock immediately on PA fault or stale telemetry.
- **MQTT Radio Power Switch (`server/internal/power`)**: Publishes `ON` to an MQTT power relay before connecting to the HL2 when an operator or CAT client arrives, and `OFF` after `hold_on_s` of inactivity (with `min_off_s` anti-cycling protection).
- **CAT & TCI (`server/internal/cat`)**: Hamlib `rigctld` (`:4532`) and ExpertSDR `TCI` 1.9 (`:40001`) servers. For remote safety, CAT/TCI PTT keys TX on behalf of the active browser operator so the browser's 500 ms deadman heartbeat and safety limits remain enforced.
- **External ATU / PA CAT (`server/internal/extcat`)**: Outbound TCP or Linux serial (`/dev/ttyUSB*`) client speaking extended Kenwood/Thetis `ZZ*` commands (`ZZFT`, `ZZOC`/`ZZOZ`, `ZZTU1;/0;`, `ZZZS;`, `ZZZA;` trip interlock, `ZZZA32;` reset).
