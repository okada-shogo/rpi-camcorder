#!/usr/bin/env bash
# Wrap raw .mjpeg recordings in an MP4 container (stream copy) so they gain a
# duration and become seekable. Raw MJPEG has no timestamps, so the frame rate
# must be guessed: 30 for NTSC, 25 for PAL.
set -euo pipefail
DIR="${1:-/var/lib/camcorder/clips}"
FPS="${2:-30}"
shopt -s nullglob
for f in "$DIR"/*.mjpeg; do
	out="${f%.mjpeg}.mp4"
	[ -e "$out" ] && continue
	echo "converting $(basename "$f") at ${FPS}fps"
	ffmpeg -y -hide_banner -loglevel error -f mjpeg -framerate "$FPS" -i "$f" -c:v copy "$out"
done
