# rpi-camcorder

A touchscreen camcorder recorder for a **Raspberry Pi Zero 2 W**, built around a
cheap 3.5" SPI display and a USB capture card, so you can digitise old camcorder
tapes: live preview, one-tap record, and a clip list you can play back on the
device.

![status](https://img.shields.io/badge/status-working-brightgreen)

## What it does

- **Live preview** of composite/S-video capture on a 480×320 panel
- **One-tap REC / STOP**, records to SD as H.264 + AAC MP4
- **Clip browser + playback** on the device
- **Live audio level meter**
- Touch input with **inset hitboxes** (compensates for the dead edges of cheap
  resistive panels)
- Optional: audio capture from the same USB grabber

## Hardware

| Part | Notes |
|---|---|
| Raspberry Pi Zero 2 W | 512 MB RAM, 4× Cortex-A53 |
| 3.5" RPi TFT | Elecrow RR035 / generic `tft35a`, **ILI9486** + **XPT2046** touch |
| USB capture card | MacroSilicon **MS210x** (`534d:0021`), UVC, composite in |

Details, pinout and the panel's SPI ceiling: [`docs/HARDWARE.md`](docs/HARDWARE.md).

## Install (existing Raspberry Pi OS)

Flash **Raspberry Pi OS Bookworm (32-bit)** with SSH enabled, boot it, then:

```bash
git clone https://github.com/okada-shogo/rpi-camcorder
cd rpi-camcorder
sudo pi/install.sh
sudo reboot
```

The installer:

- disables the desktop (`lightdm`) and boots to a console/appliance
- writes the `tft35a` overlay at 23.95 MHz, `gpu_mem=128`, pinned `core_freq`
- installs a `recorder-ui` systemd service running as the `camcorder` user
- installs `ffmpeg` + `alsa-utils`
- turns off NetworkManager Wi-Fi power-save

## Build

Cross-compile on any machine with Go ≥ 1.21:

```bash
scripts/build.sh          # -> ./camcorder (linux/arm, GOARM=7)
scripts/deploy.sh 192.168.x.x
```

`pi/install.sh` will also build on-device if Go is installed and no binary is
present.

## How the pipeline works

```
USB grabber ──YUYV──▶ ffmpeg ──▶ VC4 hardware H.264 ──▶ clip_v.mp4
                    │
                    └──scale 320x240 RGB565──▶ /dev/fb1 (SPI panel)

USB grabber ──audio──▶ arecord ──▶ clip_a.wav + level meter
                                     │
                     STOP ──▶ ffmpeg -c:v copy + AAC ──▶ clip.mp4
```

Audio is deliberately **not** in the ffmpeg video process: a live ALSA input
makes ffmpeg stall video to keep A/V sync (seconds of preview lag). Running
`arecord` separately keeps the preview real-time; the final file is muxed with a
stream copy, so there is no re-encode.

## Offload over HTTP(S)

The app serves the clip directory on the LAN at **`https://<pi>:8443/`** with
Basic auth. The installer generates the password into
`/etc/camcorder/http.env`.

- `/` — clip list, a live snapshot (refreshes ~1.5 s), inline play, download, delete
- `/play/<file>` — inline playback (H.264/AAC MP4 plays natively in browsers)
- `/clips/<file>` — download
- `/snapshot.jpg` — one JPEG frame
- `/status` — JSON (`recording`, `saving`, `clips`)

The certificate is self-signed and generated on first run, so the browser warns
once. Measured on a Zero 2 W over 2.4 GHz Wi-Fi: **~4.2 MB/s plain, ~3.8 MB/s
over TLS** — the link is the bottleneck, not encryption.

For bulk/robust transfers prefer rsync (resumes with `--partial`):

```bash
rsync -av --partial --progress shogo@<pi>:/home/shogo/clips/ ./clips/
```

## Configuration

| Env var | Default | Meaning |
|---|---|---|
| `CAMCORDER_CLIPS` | `/var/lib/camcorder/clips` | recording directory |

## Performance

Measured on a Pi Zero 2 W:

| | |
|---|---|
| Panel SPI | 23.95 MHz is the stable ceiling of this module |
| Preview | ~12–18 fps at 320×240 (SPI-bound, not CPU) |
| Hardware H.264 | 720×480 @ 30 fps, ~4 Mbit/s |
| Recording | MJPEG-in-H.264? no — H.264 passthrough, no re-encode |
| Preview latency | ~0.2–0.4 s after audio decoupling |

## Touch calibration

The app ships a calibration derived from a 4-point tap test. To recalibrate on
your panel:

```bash
sudo python3 pi/calibrate-touch.py   # tap the 4 white crosshairs
```

Then update `mapRaw()` in `app/main.go` with the printed values.

## Known limitations

- **No hardware MJPEG decode.** `vcgencmd codec_enabled MJPEG` is `disabled` on
  this SoC; only H.264/MPEG-2/VC-1 exist. We capture YUYV instead and encode
  H.264 in hardware, which avoids the problem entirely.
- **`h264_v4l2m2m` needs `-pix_fmt yuv420p`.** Forcing `nv12` makes the bottom
  half of the frame green.
- **Panel tops out at ~24 MHz.** 25/32/40 MHz produce colour corruption or
  address wrap depending on the unit.
- **No on-screen video while recording at full frame rate.** The SPI link can't
  carry 480×320 at 30 fps; preview is 320×240 and ~15 fps.
- **Playback audio** goes nowhere on the Pi (no speaker); it is for the
  recorded file, or add a USB DAC/speaker.

## Troubleshooting

See [`docs/FINDINGS.md`](docs/FINDINGS.md) for the full debugging log, including:

- Wi-Fi that joins then dies (`no-secrets` / WPA3-only BSSID)
- `lightdm` hanging 90 s on `/dev/dri` when KMS is disabled
- panel stuck white after a bad init sequence
- ffmpeg multi-input audio stalling video

## Licence

MIT
