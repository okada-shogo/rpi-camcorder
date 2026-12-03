# Hardware

## Pi

| | |
|---|---|
| Model | Raspberry Pi Zero 2 W (BCM2710A1, 4× Cortex-A53 @ 1 GHz) |
| RAM | 512 MB |
| Wi-Fi | BCM43430, **2.4 GHz only** |
| USB | single OTG port (used by the capture card) |

Power: use a **5 V / 2.5 A+** supply. The MS210x grabber draws ~300–400 mA;
a marginal supply causes brownouts and Wi-Fi drops.

## Display: Elecrow RR035 / generic "tft35a"

| | |
|---|---|
| Controller | **ILI9486** (480×320, 16-bit RGB565) |
| Touch | **XPT2046** (= ADS7846-compatible, SPI) |
| Interface | 26-pin HAT on SPI0 |

### Pinout

| Signal | Pi GPIO | Header pin |
|---|---|---|
| SCLK | GPIO11 | 23 |
| MOSI | GPIO10 | 19 |
| MISO | GPIO9 | 21 (not wired on most panels) |
| LCD CS | GPIO8 (CE0) | 24 |
| Touch CS | GPIO7 (CE1) | 26 |
| **DC** | **GPIO24** | 18 |
| **RST** | **GPIO25** | 22 (active low) |
| TP_IRQ | GPIO17 | 11 |
| Backlight | 3.3 V | — |

There is **no TE pin** on the header, so tear-free sync is not available
without soldering to the panel FPC.

### Overlay

```
dtoverlay=tft35a:rotate=90,speed=23950000,fps=60
```

- fbtft's `fb_ili9486` drives the panel as `/dev/fb1` (480×320, RGB565).
- fbtft effectively writes **MADCTL = 0x28** (`rotate=90` + the overlay's `bgr`
  boolean), i.e. MV + BGR. The framebuffer is still little-endian RGB565; the
  panel's BGR order means colours are correct with normal RGB packing.
- **SPI ceiling is ~24 MHz on this module.** Measured: 22 and 23.95 MHz clean;
  25, 32 and 40 MHz produce colour corruption (blue/green tint) or address
  wrap (top half repeated). This is the panel's limit, not the Pi's.
- `core_freq=400` / `core_freq_min=400` pins the core clock so the SPI divisor
  doesn't wander with CPU frequency scaling.

### GPU memory

```
gpu_mem=128
```

Required: with the default 64 MB the VC4 **H.264 encoder** fails with
`failed to create component ril.video_encode`.

## Capture card: MacroSilicon MS210x (`534d:0021`)

| | |
|---|---|
| Video | UVC, **MJPEG** and **YUYV**, up to 1920×1080@30 |
| Audio | UAC, **48 kHz S16_LE stereo** (ALSA card `MS210x`) |
| Latency | ~20–50 ms to V4L2 (benchmarked for MS2109 class) |

- MJPEG **cannot be decoded in hardware** on this SoC (`vcgencmd codec_enabled
  MJPEG` → `disabled`). Only H.264/MPEG-2/VC-1 are enabled.
- The app captures **YUYV** for preview and encodes H.264 in hardware, avoiding
  software JPEG decode entirely.
- Audio is captured with `arecord` in a **separate process**; see
  `docs/FINDINGS.md` for why.

## Performance

| | |
|---|---|
| Preview | 320×240 RGB565, ~12–18 fps (SPI-bound) |
| Recording | 720×480 H.264 @ 30 fps, ~4 Mbit/s, hardware encoder |
| Preview latency | ~0.2–0.4 s |
| CPU | decode-free; ~1 core for encode + UI |
