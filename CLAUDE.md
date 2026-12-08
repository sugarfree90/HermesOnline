# CLAUDE.md — Engineering & AI Agent Guide for HermesOnline

This file documents the architecture, build/test commands, and core engineering invariants for AI coding agents and contributors working on a fork of **HermesOnline**.

---

## 1. Project Overview

**HermesOnline** is a self-hosted, browser-based remote SDR transceiver server and web cockpit for the **Hermes-Lite 2 (HL2)**.

- **DSP Core (`native/`)**: **WDSP 2.11** (`libwdsp.so`) compiled via CMake with NR3 (`rnnoise`), NR4 (`libspecbleach`), NNR neural noise reduction, CESSB, CFC, and PureSignal (`calcc`/`iqc`).
- **Backend (`server/`)**: **Go 1.26+** + CGo bridge to `libwdsp.so`:
  - `internal/hl2` — OpenHPSDR Protocol 1 UDP client (`1024/udp`), N2ADR / Pico I2C (`0x1D`) bus-2 driver, and a built-in **HL2 Simulator** for hardware-free automated testing.
  - `internal/dsp` — OS-thread-pinned WDSP engine, dual-output spectrum/waterfall analyzer, IF passband analyzer, CW decoder, PureSignal display bridge, and TX safety watchdog.
  - `internal/rtc` — `pion/webrtc/v4` audio (48 kHz stereo Opus) and unreliable/unordered `spectrum` DataChannel (`ordered: false, maxRetransmits: 0`) over a single ICE UDP mux port (`50000/udp`, optional ICE-TCP fallback).
  - `internal/station` — radio state machine, persistence (`state.json`), TX sequencer delays, SWR foldback protection, CWX keyer, sleep mode, and TX session JSONL logging.
  - `internal/amp` & `internal/power` — MQTT / HTTP Push / HTTP Poll amplifier & ATU telemetry with safety interlock, plus MQTT remote power-relay switching when the station is idle or active.
  - `internal/cat` & `internal/extcat` — Hamlib `rigctld` TCP server (`:4532`), ExpertSDR `TCI` 1.9 WebSocket server (`:40001`), and serial/TCP extended Kenwood `ZZ*` client for external ATUs/PAs.
  - `internal/api` — HTTP REST API, `/ws/control` WebSocket, shared-password access (chosen in the browser on the first start and kept in `DATA_DIR/auth.json`, unless `AUTH_MODE` / `ADMIN_PASSWORD` set it), single-operator session handover/knocking, self-signed station TLS CA (`/hermes-ca.crt`), and embedded SPA (`internal/webui`).
- **Frontend (`web/`)**: **React 19 + TypeScript + Vite + Tailwind CSS + Zustand + WebGL2 + PWA**:
  - GPU-accelerated WebGL2 ring-buffer waterfall (`R8` texture + 1D palette LUT shader + per-row `centerHz` UV shift for smear-free tuning), Canvas 2D panadapter, IF passband & notch editor, PureSignal `AmpView`, and a 12-column WYSIWYG customizable Amplifier & ATU dashboard.

---

## 2. Build & Test Commands

Run builds and CGo tests on Linux (or WSL2 on Windows):

```bash
# Build libwdsp.so (WDSP 2.11 + NR3 + NR4)
make native

# Run Go backend tests with race detector (uses the built-in HL2 Simulator; never transmits RF)
cd server && WDSP_WISDOM_SKIP=1 go test -p 2 ./... -race

# Run frontend unit tests and production bundle check
cd web && npm test && npm run build

# Scan staged/untracked files for accidental secrets or private patterns before committing
bash scripts/check-private.sh
```

---

## 3. Core Engineering Invariants

1. **Non-Blocking Radio UDP Loops**: The Protocol 1 EP6 RX and EP2 TX goroutines must never block on WDSP, WebRTC, MQTT, or WebSockets. Exchange samples via lock-free / non-blocking ring buffers, and pace EP2 TX packets strictly from received EP6 RX samples (`sample_rate / 48000` fractional credit).
2. **Pinned OS Thread & 32-Byte SIMD Alignment for WDSP**: CGo calls into `fexchange0` / `Spectrum0` / `GetPixels` run on a dedicated `runtime.LockOSThread()` worker. Preserve the 32-byte `posix_memalign` allocator in `native/wdsp/linux_port.{h,c}` for AVX2 safety.
3. **Media vs. Control Separation**: Audio runs over WebRTC Opus (48 kHz, 20 ms frames) and spectrum frames run over an unordered, zero-retransmit WebRTC DataChannel (`uint8` bins) so packet loss on a VPN/WAN link never causes TCP head-of-line stalls.
4. **TX Safety First**:
   - **Deadman switch (≤ 500 ms)**: Missing browser `tx_heartbeat` messages (sent every 150 ms while keyed) immediately drop `MOX` and flush TX IQ.
   - **Hardware & PA protection**: Automatic TX drop (or optional SWR power wind-back) on high SWR, open-antenna full reflection, HL2 PA over-temperature, TX timeout (TOT: 180 s by default; the operator may lengthen it up to 24 h or turn it off, every other drop stays), IARU bandplan out-of-band lock, or external amplifier/CAT fault interlock.
   - **Automated tests must never key real RF hardware** — always test against `Sim: true` (`hl2.Simulator`).
5. **Raw Browser Microphone Capture**: `navigator.mediaDevices.getUserMedia` for TX voice must disable browser DSP (`echoCancellation: false`, `noiseSuppression: false`, `autoGainControl: false`) so server-side WDSP (Phase Rotator, EQ, Leveler, CFC, CESSB, ALC) receives clean audio. The WebRTC mic track is enabled only while this browser holds voice MOX; the live level in the MOX button (`web/src/net/micLevel.ts`) reads a clone of the track locally and never sends audio.
6. **License Hygiene (`GPL-2.0-or-later`)**:
   - All original source files carry `SPDX-License-Identifier: GPL-2.0-or-later`.
   - Preserve all upstream copyright headers in `native/` and keep [`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md) and [`THIRD-PARTY-LICENSES/`](THIRD-PARTY-LICENSES/) up to date when adding dependencies.
   - Do not vendor GPL-3.0-only or incompatible code into this repository.
