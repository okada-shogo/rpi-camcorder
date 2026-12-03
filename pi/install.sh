#!/usr/bin/env bash
# rpi-camcorder installer for Raspberry Pi OS Bookworm (32-bit).
# Run as root on the Pi:  sudo pi/install.sh
set -euo pipefail

if [ "$(id -u)" -ne 0 ]; then
	echo "must be run as root (sudo pi/install.sh)" >&2
	exit 1
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

echo "== packages =="
apt-get update
DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
	ffmpeg alsa-utils

echo "== user =="
if ! id camcorder >/dev/null 2>&1; then
	useradd -r -G video,input,audio -d /var/lib/camcorder -s /usr/sbin/nologin camcorder
fi
install -d -o camcorder -g camcorder /var/lib/camcorder/clips
install -d /opt/camcorder

echo "== http password =="
install -d -m 0755 /etc/camcorder
if [ ! -f /etc/camcorder/http.env ]; then
	PASS=$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 20)
	printf 'CAMCORDER_HTTPS=:8443\nCAMCORDER_USER=camcorder\nCAMCORDER_PASS=%s\nCAMCORDER_CERT_DIR=/var/lib/camcorder\n' "$PASS" >/etc/camcorder/http.env
	chmod 600 /etc/camcorder/http.env
	echo "HTTP password written to /etc/camcorder/http.env"
fi

echo "== binary =="
BIN="$ROOT/camcorder"
if [ ! -x "$BIN" ]; then
	if command -v go >/dev/null 2>&1; then
		( cd "$ROOT" && GOOS=linux GOARCH=arm GOARM=7 \
			go build -trimpath -ldflags="-s -w" -o camcorder ./app )
		BIN="$ROOT/camcorder"
	else
		echo "No prebuilt ./camcorder and no Go toolchain." >&2
		echo "Run scripts/build.sh on a host and copy ./camcorder here." >&2
		exit 1
	fi
fi
install -m 0755 "$BIN" /opt/camcorder/camcorder

echo "== service =="
install -m 0644 "$ROOT/pi/systemd/recorder-ui.service" /etc/systemd/system/recorder-ui.service
systemctl daemon-reload
systemctl enable recorder-ui.service

echo "== boot config =="
CONF=/boot/firmware/config.txt
[ -f "$CONF" ] || CONF=/boot/config.txt
cp -n "$CONF" "$CONF.bak.$(date +%s)" 2>/dev/null || true
sed -i '/dtoverlay=tft35a/d; /^gpu_mem=/d; /^core_freq=/d; /^core_freq_min=/d' "$CONF"
cat >>"$CONF" <<'EOF'

# --- rpi-camcorder ---------------------------------------------------------
hdmi_force_hotplug=1
dtparam=spi=on
# ILI9486 panel; 23.95 MHz is the stable maximum for this module.
dtoverlay=tft35a:rotate=90,speed=23950000,fps=60
# Keep the legacy firmware display path so fbtft works; no KMS.
disable_fw_kms_setup=1
core_freq=400
core_freq_min=400
# 128M GPU memory is required for the VC4 H.264 encoder to initialise.
gpu_mem=128
# --- end rpi-camcorder -----------------------------------------------------
EOF

echo "== desktop off =="
systemctl set-default multi-user.target
systemctl disable lightdm 2>/dev/null || true
sed -i 's|^[[:space:]]*fbcp &|# fbcp disabled by rpi-camcorder|' /etc/rc.local 2>/dev/null || true

echo "== wifi power save off =="
install -d /etc/NetworkManager/conf.d
printf '[connection]\nwifi.powersave = 2\n' >/etc/NetworkManager/conf.d/wifi-powersave-off.conf

echo "== keyboard =="
if [ -f /etc/default/keyboard ]; then
	sed -i 's/^XKBLAYOUT=.*/XKBLAYOUT="us"/' /etc/default/keyboard
fi

echo
echo "Installed. Reboot to apply display/kernel settings:  sudo reboot"
