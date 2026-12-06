# Debugging log / gotchas

Everything below was hit and solved while bringing this device up. They are the
non-obvious things that will bite anyone rebuilding it.

## Wi-Fi joins once, then never comes back

**Symptom:** the Pi is alive (screen works, keyboard works) but is unreachable.
NetworkManager logs:

```
device (wlan0): no secrets: No agents were available for this request.
state change: need-auth -> failed (reason 'no-secrets')
```

**Cause:** the connection profile has `psk-flags=1` (agent-owned) or no PSK at
all, and there is no secret agent on a headless/console session. The password
you type at a console `nmcli` prompt is not always persisted.

**Fix:** store the PSK in the profile:

```bash
sudo nmcli connection modify TheHouse wifi-sec.psk 'password' wifi-sec.psk-flags 0
```

Also check the AP: a single SSID broadcast by several BSSIDs with **mixed
security** (e.g. one WPA2, one WPA3-only) will fail intermittently. The Pi's
`wpa-psk` profile cannot join the WPA3-only BSSID; supplicant then temp-disables
the SSID (`auth_failures=N`) and NM reports `no-secrets`. Pin the BSSID or make
all 2.4 GHz BSSIDs use the same mode.

**Related:** `wifi.powersave = 2` in `/etc/NetworkManager/conf.d/` removes the
500–1500 ms ping spikes caused by the radio sleeping between beacons.

## The desktop hangs for 90 s at boot

**Symptom:** after upgrading to a recent Raspberry Pi OS, `graphical.target`
waits ~90 s; `lightdm` does not start until a manual `systemctl start lightdm`.

**Cause:** the newer `lightdm` unit has

```
After=... dev-dri-card0.device dev-dri-renderD128.device
Wants=dev-dri-card0.device dev-dri-renderD128.device
```

`/dev/dri` only exists with KMS (`vc4-kms-v3d`). This box deliberately uses the
legacy firmware display path for fbtft, so those device units never appear and
systemd waits out the 90 s device timeout.

**Fix:** this project disables the desktop entirely (`multi-user.target`).
If you need to keep it, shadow the unit without the `/dev/dri` deps, or set
`DefaultDeviceTimeoutSec=5` in `/etc/systemd/system.conf.d/`.

## Panel goes solid white after bad init sequences

Writing invalid init sequences over SPI can leave the ILI9486 in a state where
it shows a blank (backlit white) screen and no longer responds to a soft reset.
A reboot may not help because the panel controller keeps its state.

**Fix:** full power cycle (unplug 5 V for ~10 s). Then let fbtft re-init it.

## Custom `spidev` driver abandoned

We tried to drive the panel directly from userspace (`spidev` + GPIO) to get
dirty rectangles and hardware scroll. The exact fbtft init sequence was
replicated (16-bit register framing, MADCTL 0x28) but the panel would not render
correctly, so the project stayed on `fbtft`. Notes for anyone retrying:

- The overlay sets `regwidth = 16`, so fbtft frames **every register byte as a
  16-bit big-endian word** (`cpu_to_be16`), e.g. command `0x36` → `00 36`,
  data `0x28` → `00 28`. Pixel data is 16-bit big-endian.
- Effective MADCTL is `0x28` (MV + BGR), not `0x20`.
- MISO is not wired on the HAT, so registers cannot be read back.
- `spidev` caps a single `write()` at `bufsiz` (4096 by default); raise it with
  `spidev.bufsiz=524288` on the kernel command line.

## No hardware MJPEG decode

`v4l2jpegdec` fails:

```
bcm2835_mmal_vchiq: vchiq_mmal_component_init: failed to create component -62
bcm2835-codec: failed to create component ril.video_decode
```

`vcgencmd codec_enabled MJPEG` → **disabled**. The VC4 hardware decoder supports
H.264/MPEG-2/VC-1 only, and only H.264 is enabled by default. There is no MJPEG
licence to enable. Capture **YUYV** instead.

## Hardware H.264 encoder

With `gpu_mem=64` the encoder fails:

```
failed to create component ril.video_encode
```

With `gpu_mem=128` it works. Two traps:

- ffmpeg's `h264_v4l2m2m` must be given **`-pix_fmt yuv420p`**. Forcing
  `-pix_fmt nv12` makes the **bottom half of the frame solid green**.
- The encoder is real (720×480 @ 30 fps), unlike MJPEG decode.

## ffmpeg: adding audio makes the preview lag seconds

A pipeline with a live `-f v4l2` video input **and** a live `-f alsa` audio input
runs at 30 fps but sits seconds behind real time. ffmpeg's demux/mux loop lets
the USB audio clock stall the video.

**Fix used here:** capture audio in a **separate `arecord` process**, and mux the
WAV into the final MP4 on STOP with `-c:v copy` (no re-encode). The preview
pipeline has no audio input, so it stays real-time. Alternatives:
`-max_interleave_delta 0`, `-use_wallclock_as_timestamps 1`, or GStreamer with
leaky queues.

The same separation fixes **audio static every few seconds** caused by the
audio thread being starved by the software JPEG decoder — another reason to
capture YUYV and hardware-encode.

## Touch calibration

The XPT2046 is noisy and the panel has dead edges. Calibrated mapping (4-point
tap test):

```
sx = 40 + (3603 - raw_y) * 0.1284
sy = 40 + (raw_x - 436) * 0.08302
```

i.e. screen X comes from inverted raw Y (the panel is mounted rotated 90°).
All hitboxes are inset 12 px from the visible button edges to avoid the dead
border.

## Performance numbers

- Panel: 480×320 RGB565 = 300 KB/frame; at 24 MHz full-frame ≈ 9 fps.
- Preview region 320×240 ≈ 13–18 fps (fbtft sends full dirty scanlines).
- H.264 recording: no re-encode, ~4 Mbit/s.
- Audio: 48 kHz stereo AAC 128 kbit/s.

## Power loss / interrupted mux corrupts clips

The app records video to `<clip>_v.mkv` and audio to `<clip>_a.aac` continuously,
then muxes them into `<clip>.mp4` on STOP.

The original implementation muxed a WAV with AAC encoding under a **45 s
timeout**. Recordings longer than ~45 s exceeded it, so ffmpeg was killed
mid-write and left partial MP4s (sizes like 4/8/16/68 MB) with no `moov` atom.
The failure path also deleted the `_v.mkv`/`_a.wav`, making recovery impossible.

Fixes:

- audio is encoded to **AAC during capture**, so the final mux is `-c:a copy`
  (fast, no timeout risk)
- the mux writes `<clip>.tmp.mp4` and **renames on success**, so a partial file
  never appears as a finished clip
- on failure the `_v.mkv`/`_a.aac` are **kept**
- `recoverRecordings()` muxes leftover `_v.mkv` + `_a.aac` on boot
- 0-byte files and `_v`/`_a`/`.tmp` names are hidden from the UI

The `_v.mkv` buffer is Matroska and streaming-friendly, so a power cut during
recording usually leaves a playable file up to the last written cluster.

## Repairing a truncated MP4 (missing moov)

If a recording is killed mid-mux, the `.mp4` may contain `ftyp` + `mdat` but no
`moov`, so players reject it. The sample data is still there; rebuild the index
with `untrunc` using a healthy clip from the same recorder as the reference:

```bash
sudo apt install ffmpeg libavformat-dev libavcodec-dev libavutil-dev libswresample-dev
git clone --depth 1 https://github.com/anthwlock/untrunc
cd untrunc && make -j4

./untrunc -n /path/to/healthy.mp4 /path/to/broken.mp4
# -> broken.mp4_fixed.mp4
```

`untrunc` scans the `mdat`, infers sample boundaries from the H.264 NAL
structure, and writes a new `moov`. In testing it recovered a 66 MB partial into
2 min 12 s of clean H.264/AAC, and 16/8 MB partials into 32 s / 16 s. Verify
with:

```bash
ffmpeg -v error -i fixed.mp4 -f null -
```

This works even when the `_v.mkv` source is gone, because the partial `.mp4`
itself still holds the media samples.
