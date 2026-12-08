<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Third-Party Notices & Acknowledgments

HermesOnline is distributed under the **GNU General Public License, version 2
or (at your option) any later version** (`GPL-2.0-or-later`). The full GPL v2
license text is in [`LICENSE`](LICENSE).

The server binary links against `libwdsp.so` (built from `native/`) and the
system FFTW3 libraries, so the combined work is conveyed under
`GPL-2.0-or-later`. Every vendored source file retains its original copyright
and license header unchanged. Verbatim upstream license texts for vendored and
bundled runtime dependencies are preserved in
[`THIRD-PARTY-LICENSES/`](THIRD-PARTY-LICENSES/).

---

## 1. Vendored C / DSP Libraries & Runtime Assets (`native/`)

| Component | Origin / Author / Version | License | How It Is Used | Preserved License Text |
| --- | --- | --- | --- | --- |
| **WDSP 2.11** | Warren Pratt (NR0V) — <https://github.com/TAPR/OpenHPSDR-wdsp> (`GetWDSPVersion() == 211`, including NNR neural noise-reduction networks `nnr_model_0..3.c`). Linux portability layer `linux_port.{c,h}` by John Melton (G0ORX/N6LYT). NR3/NR4/impulse-cache wrappers (`rnnr.c`, `sbnr.c`, `impulse_cache.c`) by Richard Samphire (MW0LGE, Thetis). Linux build & WDSP 2.11 integration patches from `station-engine/native/wdsp/` (commit `662bda4c`; see `native/wdsp/ZEUS-PATCHES.md`). | GPL-2.0-or-later | Source in `native/wdsp/`, compiled into `libwdsp.so` and linked by the Go server via CGo. Runtime data files `native/assets/calculus` and `native/assets/zetaHat.bin` are WDSP NR2 tables. | `WDSP-LICENSE`, `WDSP-NOTICE` |
| **libspecbleach** | Luciano Dato (<https://github.com/lucianodato/libspecbleach>), MW0LGE-adapted snapshot as carried by Thetis / station-engine (see `native/libspecbleach/VENDORING.md`). | LGPL-2.1-or-later | Source in `native/libspecbleach/`, compiled statically into `libwdsp.so` for NR4 spectral noise reduction. | `libspecbleach-LICENSE` |
| **RNNoise** | Jean-Marc Valin / Xiph.Org Foundation, Mozilla Corporation, Amazon — commit `70f1d256acd4b34a572f999a05c87bf00b67730d` (<https://github.com/xiph/rnnoise>, see `native/rnnoise/VENDORING.md`). | BSD-3-Clause | Source in `native/rnnoise/`, compiled statically into `libwdsp.so` for NR3. Runtime weights `native/assets/rnnoise-default.bin` are distributed under the same BSD-3-Clause terms. | `RNNoise-COPYING` |

---

## 2. Dynamically Linked System Libraries

| Component | Origin / Author | License | How It Is Used | Preserved License Text |
| --- | --- | --- | --- | --- |
| **FFTW 3** | Matteo Frigo and Massachusetts Institute of Technology (<https://www.fftw.org/>) | GPL-2.0-or-later | Not vendored; linked dynamically at runtime (`libfftw3.so.3`, `libfftw3f.so.3`). | `FFTW-COPYING`, `FFTW-COPYRIGHT` |
| **libopus** | Xiph.Org Foundation, Skype Limited, Octasic, Jean-Marc Valin, Timothy B. Terriberry, CSIRO, Gregory Maxwell, Mark Borgerding, Erik de Castro Lopo (<https://opus-codec.org/>) | BSD-3-Clause | Not vendored; loaded dynamically at runtime via `dlopen("libopus.so.0")` for 48 kHz WebRTC audio encoding/decoding. | `libopus-BSD-3-Clause` |

---

## 3. Go Server Dependencies (`server/go.mod`)

These modules are compiled into the `hermes-online` server binary:

| Module | Author / Project | License | Notes & Preserved License Text |
| --- | --- | --- | --- |
| `github.com/pion/webrtc/v4`, `github.com/pion/ice/v4`, and `github.com/pion/*` transitive packages | Pion contributors (<https://github.com/pion/webrtc>) | MIT | WebRTC stack, ICE UDP/TCP muxing, SRTP, SCTP DataChannels. Text: `Pion-MIT`. |
| `github.com/coder/websocket` | Coder Technologies & contributors (<https://github.com/coder/websocket>) | ISC | Control & telemetry WebSocket transport (`/ws/control`). Text: `coder-websocket-ISC`. |
| `github.com/eclipse/paho.mqtt.golang` | Eclipse Paho Project (<https://github.com/eclipse/paho.mqtt.golang>) | Dual: EPL-2.0 **or EDL-1.0 (BSD-3-Clause)** | **HermesOnline elects the Eclipse Distribution License v1.0 (EDL-1.0 / BSD-3-Clause) option** for compatibility with GPL-2.0-or-later. Texts: `paho.mqtt.golang-EDL-1.0`, `paho.mqtt.golang-NOTICE`. |
| `golang.org/x/crypto`, `x/net`, `x/sync`, `x/sys`, `x/time` | The Go Authors (<https://go.dev/>) | BSD-3-Clause | Cryptography, networking, and Linux serial `termios` (`unix`) support. Text: `Go-x-BSD-3-Clause`. |
| `github.com/google/uuid` | Google Inc. (<https://github.com/google/uuid>) | BSD-3-Clause | Transitive dependency of Pion WebRTC. Text: `google-uuid-BSD-3-Clause`. |
| `github.com/wlynxg/anet` | wlynxg (<https://github.com/wlynxg/anet>) | BSD-3-Clause | Transitive network-interface helper used by Pion ICE. Text: `wlynxg-anet-BSD-3-Clause`. |
| `github.com/gorilla/websocket` | The Gorilla WebSocket Authors (<https://github.com/gorilla/websocket>) | BSD-2-Clause | Transitive dependency of `paho.mqtt.golang`. Text: `gorilla-websocket-BSD-2-Clause`. |

---

## 4. Web Frontend Runtime Dependencies (`web/package.json`)

These packages are bundled into the browser UI (`web/dist/`):

| Package | Author / Project | License | Preserved License Text |
| --- | --- | --- | --- |
| `react`, `react-dom` (and `scheduler`) | Meta Platforms, Inc. and affiliates (<https://react.dev/>) | MIT | `React-MIT` |
| `zustand` | Paul Henschel and contributors (<https://github.com/pmndrs/zustand>) | MIT | `Zustand-MIT` |
| `tailwindcss` | Tailwind Labs, Inc. (<https://tailwindcss.com/>) | MIT | `TailwindCSS-MIT` |

*(Build-only developer tools such as Vite, TypeScript, and Vitest are not distributed in the runtime binary or web bundle.)*

---

## 5. Acknowledgments & Reference Projects

HermesOnline stands on the shoulders of the open-source amateur-radio SDR community. Aside from the vendored `native/` C libraries listed in Section 1, the Go server and TypeScript/WebGL2 browser client are original implementations informed by studying the hardware specifications, protocols, and UX ideas of the following projects:

- **Hermes-Lite 2** — Steve Haynal (KF7O) and contributors (<https://github.com/softerhardware/Hermes-Lite2>): open-hardware HF DDC/DUC transceiver specification, FPGA gateware register map (`control.v`, `dsopenhpsdr1.v`, `usopenhpsdr1.v`, `ad9866.v`), and `hermeslite.py` reference formulas.
- **N2ADR Filter Board & HL2 IO Board** — James Ahlstrom (N2ADR) and contributors: J16 Open-Collector filter routing and Pico I2C (`0x1D`) register interface for antenna switching, RF input routing, and ATU handshaking.
- **OpenHPSDR & WDSP** — Warren Pratt (NR0V), John Melton (G0ORX/N6LYT), TAPR, and the OpenHPSDR community: OpenHPSDR Protocol 1 and the WDSP digital signal processing engine.
- **Thetis** — Doug Wigley (W5WC), Richard Samphire (MW0LGE), Reidar (`ramdor`), and contributors (<https://github.com/ramdor/Thetis>, `GPL-2.0-or-later`): inspiration for panadapter/waterfall ergonomics, color palettes (`Enhanced`, `SPECTRAN`, `LinRad`), linear-domain noise-floor estimation (`processNoiseFloor`), log-recursive trace averaging, anti-smear waterfall shifting, band-stacking registers, per-band Open-Collector & antenna matrices, SWR power foldback, PureSignal `AmpView` linearity/phase visualization, and extended Kenwood `ZZ*` CAT commands for external ATUs/PAs.
- **Station-Engine** (<https://github.com/station-engine/station-engine>, native WDSP 2.11 tree and Protocol 1 libraries under `GPL-2.0-or-later`): source of the Linux-portable `native/wdsp` 2.11 tree, `native/rnnoise`, and `native/libspecbleach`, as well as reference documentation for Hermes-Lite 2 hybrid AD9866 coarse + DSP fine TX drive scaling, dual-subframe EP6 telemetry parsing, and bus-2 I2C framing.
- **Quisk** — James Ahlstrom (N2ADR) (<https://github.com/jimahlstrom/quisk>, `GPL-2.0-or-later`): reference for clean RX-paced TX packet scheduling (`sample_rate / 48000` fractional credit) and HL2 start/stop lifecycle handling.
- **Hamlib (`rigctld`)** & **Expert Electronics (`TCI` 1.9)**: publicly documented network rig-control protocols implemented in `server/internal/cat/` for WSJT-X, JTDX, fldigi, N1MM+, and logging software.

---

## 6. Modifications Made by HermesOnline to `native/`

- `native/wdsp/linux_port.{h,c}`: `_aligned_malloc(x, y)` calls `wdsp_aligned_malloc()`, a `posix_memalign()` wrapper guaranteeing at least 32-byte alignment (required for AVX2 SIMD stability on Linux) and returning `NULL` on allocation failure; `_aligned_free()` calls `free()`.
- `native/wdsp/wdsp.h`: declares `wdsp_aligned_malloc()` / `wdsp_aligned_free()` and includes `<stddef.h>`.
- `native/wdsp/CMakeLists.txt`: project description metadata only.

## 7. Deliberately Excluded Components & Trademark Disclaimer

To keep the entire distribution strictly under `GPL-2.0-or-later`, no GPL-3.0 or third-party SDK directories from reference trees were copied (specifically excluding any ASIO SDK bridges, `wsprd`, `codec2`, `radae`, or `SpeTaurus` amplifier code).

HermesOnline is an independent personal open-source project. It is not affiliated with, sponsored by, or endorsed by the Hermes-Lite 2 project, OpenHPSDR, TAPR, Thetis, Quisk, Expert Electronics, or Zeus / Station-Engine. All product and project names (including *Hermes-Lite*, *Thetis*, *Zeus*, *ZeusSDR*, *Quisk*, *ExpertSDR*, and *TCI*) belong to their respective owners and are used strictly for factual attribution and protocol interoperability descriptions.
