<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Deploying HermesOnline with Docker

HermesOnline runs as a single multi-stage Docker container (`Dockerfile` in the repository root) using `network_mode: host`, storing persistent state in the `hermes_data` volume (`/data`: `config.json`, `state.json`, `auth.json`, TX presets, TX session logs, station TLS CA, and optional FFTW wisdom).

All examples below use RFC 5737 documentation addresses (`192.0.2.10` for the Linux station host, `192.0.2.0/24` for the radio LAN). Replace them with your own station host IP or hostname.

| Port | Purpose | Notes |
| --- | --- | --- |
| `8090/tcp` | HTTP API, `/ws/control`, embedded web UI | Plain HTTP or upstream behind an HTTPS reverse proxy |
| `8091/tcp` | Built-in HTTPS server (`HTTPS_ADDR`) | Auto-generates a station CA certificate so browser microphone access works without an external reverse proxy |
| `50000/udp` | WebRTC media & spectrum (`pion/webrtc` ICE UDP mux) | Direct UDP path (Opus 48 kHz audio + unordered `spectrum` DataChannel) |
| `50000/tcp` | Optional WebRTC ICE-TCP (`WEBRTC_TCP=true`) | Fallback for networks that block UDP |
| `1024/udp` | OpenHPSDR Protocol 1 to Hermes-Lite 2 | Broadcast discovery & IQ stream on the radio LAN |
| `4532/tcp` | Hamlib `rigctld` CAT server (optional, *Settings → CAT*) | Unauthenticated — keep restricted to LAN / VPN |
| `40001/tcp` | ExpertSDR `TCI` 1.9 WebSocket server (optional, *Settings → CAT*) | Unauthenticated — keep restricted to LAN / VPN |

---

## 1. Building or Starting the Container

### Option A: Direct Compose Build on the Station Host

```bash
git clone https://github.com/sugarfree90/HermesOnline.git
cd HermesOnline/deploy
cp .env.example .env
nano .env               # Optional: HERMES_SIM=true for a dry run (the password is chosen in the browser, see below)
docker compose up -d --build
docker compose logs -f hermes-online
```

### Option B: Build on a Faster Workstation and Transfer the Image

Compiling WDSP (`nnr_model_*.c` neural weights with `-O3`) temporarily uses >1 GiB of RAM during compilation. If your station host is a small mini-PC or SBC, you can build on another `x86_64` workstation (the image uses portable `x86-64` flags; FFTW selects SIMD paths such as AVX2 at runtime) and copy the image over SSH:

```bash
docker build -t hermes-online:latest --build-arg VERSION=$(git describe --tags --always --dirty) .
docker save hermes-online:latest | gzip | ssh user@192.0.2.10 'gunzip | docker load'
```

Then on `192.0.2.10` copy `deploy/docker-compose.yml` and `deploy/.env.example`, create `.env`, and start without rebuilding:

```bash
docker compose up -d --no-build
curl -sf http://127.0.0.1:8090/api/health | jq .
```

### First Start: Choose How the Station Is Protected

On a fresh `/data` volume the station starts **locked**. Open `http://192.0.2.10:8090/` (or `https://192.0.2.10:8091/`) and the first screen asks how it is protected:

- **Password (recommended)**: one shared password (at least 8 characters) for every browser, stored as a bcrypt hash in `/data/auth.json`.
- **No password**: anyone who can reach the server can operate the radio and transmit. Choose this only on a trusted LAN or behind a VPN.

Until the choice is made the server answers every radio request with `401`, and the first visitor decides, so do it right after the first start (the server log says `access not set up yet` while it is pending). Change it later in *Settings → Access*; a new password signs out every other browser. Forgot the password? Delete `auth.json` and restart, and the first-start screen comes back:

```bash
docker compose exec hermes-online rm /data/auth.json && docker compose restart hermes-online
```

To manage access in `.env` instead (the web UI then cannot change it):

| `.env` | Result |
| --- | --- |
| nothing (default) | Chosen in the browser on the first start, kept in `/data/auth.json` |
| `ADMIN_PASSWORD=…` or `ADMIN_PASSWORD_HASH='…'` | Always this password |
| `AUTH_MODE=password` and no password | A password is required; it is set in the browser on the first start ("no password" is not offered) |
| `AUTH_MODE=none` | No password (trusted LAN / VPN only) |

The session cookie is marked `Secure` on HTTPS requests (and always with `SECURE_COOKIE=true`), so signing in works over plain `http://` on the LAN as well.

---

## 2. Pre-Generating FFTW Wisdom (Recommended Once)

Without saved wisdom, FFTW measures FFT plans on startup (~10–20 seconds before `station ready`). Generating wisdom once writes `/data/wdspWisdom01` into the volume so subsequent starts complete in **< 0.1 s**:

```bash
docker compose stop hermes-online
docker compose run --rm hermes-online --build-wisdom
docker compose up -d
```

---

## 3. Linux Kernel UDP Receive Buffer (`rmem_max`)

At 192 kHz or 384 kHz IQ sample rates, the Protocol 1 client requests a 4 MiB UDP receive socket buffer (`SO_RCVBUF`). Linux clamps this to `net.core.rmem_max` (often ~208 KiB by default), which can cause occasional EP6 packet drops under transient CPU load. Because the container uses `network_mode: host`, raise `rmem_max` on the Linux host:

```bash
sudo sysctl -w net.core.rmem_max=8388608
echo 'net.core.rmem_max=8388608' | sudo tee /etc/sysctl.d/90-hermes.conf
```

You can verify zero lost packets via `GET /api/health` → `link.ep6_lost`.

---

## 4. HTTPS & Browser Microphone Access

Web browsers expose microphone capture (`navigator.mediaDevices.getUserMedia`) **only** on secure origins (`https://` or `http://localhost`). Opening plain `http://192.0.2.10:8090` from a remote laptop allows receiving, waterfall tuning, TUNE, and CWX, **but voice TX requires HTTPS**.

### Option 4a: Built-In Station HTTPS (`HTTPS_ADDR`, Default `:8091`)

Out of the box, HermesOnline generates a local station Certificate Authority (`/data/tls/ca.crt` and `/data/tls/ca.key`) and issues a TLS server certificate covering detected LAN IPs plus any extra VPN IPs or DNS names listed in `TLS_HOSTS`:

1. Download the station CA certificate once per client device: `http://192.0.2.10:8090/hermes-ca.crt` (or `https://192.0.2.10:8091/hermes-ca.crt`).
2. Import it into your OS/browser Trusted Root Certification Authorities store (e.g. on Windows: *Install Certificate → Local Machine → Trusted Root Certification Authorities*; in Firefox: *Settings → Certificates → Import*) and restart the browser.
3. Open `https://192.0.2.10:8091/` — voice TX microphone access and standalone PWA installation work cleanly with no browser warnings.

*(Keep `/data/tls/ca.key` private on the server.)*

### Option 4b: External HTTPS Reverse Proxy (Nginx / Caddy / Nginx Proxy Manager)

If you prefer a public or split-DNS domain with Let's Encrypt:

- Forward `https://radio.example.org` → `http://<host-ip>:8090` with **WebSocket support enabled** (`/ws/control`).
- Pass `X-Forwarded-Proto` so the session cookie is marked `Secure` (Caddy and Nginx Proxy Manager do this by default; plain nginx: `proxy_set_header X-Forwarded-Proto $scheme;`), or set `SECURE_COOKIE=true`.
- Increase WebSocket idle timeouts so silent listening sessions do not drop after 60 seconds:
  ```nginx
  proxy_read_timeout 3600s;
  proxy_send_timeout 3600s;
  proxy_buffering off;
  client_max_body_size 1m;
  ```
- Note: WebRTC audio and waterfall data still travel directly over **`50000/udp`** (not through the HTTP proxy).

---

## 5. Remote Access over VPN (WireGuard / Tailscale / OpenVPN)

HermesOnline uses ~150–400 kbps total over WAN/VPN (~32–48 kbps Opus audio + ~100–300 kbps `uint8` spectrum DataChannel + ~10 kbps WebSocket control).

- By default, the WebRTC server advertises non-bridge host network interfaces (skipping `docker0`, `br-*`, `veth*`, `virbr*`). You can restrict advertised interfaces explicitly via `WEBRTC_INTERFACES=eth0,wg0`.
- **Tailscale on the station host**: Tailscale `100.x.y.z` addresses are discovered automatically (add the Tailscale IP/MagicDNS name to `TLS_HOSTS` if using built-in HTTPS).
- **WireGuard / site-to-site VPN on a router**: ensure the VPN client routes to the station host IP and allow **`8091/tcp`** (or `443/tcp`) plus **`50000/udp`** through the firewall. If NAT maps the host to a different IP, set `WEBRTC_NAT1TO1_IPS`.
- **Strict TCP-only networks**: set `WEBRTC_TCP=true` and allow `50000/tcp`.

---

## 6. Idle Radio Sleep & MQTT Power Relay

- **Stream Sleep (`hl2.sleep_after_s`, default 600 s)**: When no browser or CAT/TCI client is connected and TX is idle, HermesOnline sends a Protocol 1 stop frame (`EF FE 04 00`). Network traffic and DSP CPU drop to near zero (`radio.stream = "sleeping"`), and the radio wakes within milliseconds when a client connects.
- **MQTT Power Switch (*Settings → Radio → Radio power switch (MQTT)*)**: Optionally publishes `ON` / `OFF` payloads to an MQTT smart plug or 12 V relay topic (`hold_on_s` idle delay before power-off, `min_off_s` anti-flap cooldown before re-powering).

---

## 7. Safe First-TX Checklist (Dummy Load Only)

Automated tests run exclusively against the built-in simulator and never key real RF. Before transmitting on real hardware for the first time:

1. Connect a **50 Ω dummy load** directly to the Hermes-Lite 2 (disconnect antennas and keep external amplifiers bypassed/off).
2. In *Settings → Radio → TX safety limits*, set conservative initial caps (e.g. **Max drive 10%**, **SWR limit 1.8**, **PA temp 50 °C**, **TX timeout 60 s**) and click **Save**.
3. Test **TUNE** at 5–10% drive and verify:
   - `Esc` immediately drops TX,
   - closing the browser tab triggers the **≤ 500 ms deadman drop** (`DROPPED (deadman: ...)` in `docker logs hermes-online`),
   - forward power matches an external wattmeter (adjust *Settings → Radio → SWR bridge volt* if needed; `W = V² / bridge_volt`).
4. Only after dummy-load verification and SWR/interlock checks should you connect a matched antenna or enable external PA integration.

---

## 8. Backing Up Configuration

```bash
docker run --rm -v hermes_data:/data -v "$PWD":/backup debian:bookworm-slim \
  tar czf /backup/hermes-data-$(date +%F).tgz -C /data .
```
