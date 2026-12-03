#!/usr/bin/env python3
"""Touch calibration v2: white crosshair, 2s lockout after each tap,
progress dots. Tap the crosshair 4 times, waiting for it to move."""
import os, struct, time, select

W, H = 480, 320
FB = "/dev/fb1"
EV = "/dev/input/event2"

WHITE = 0xFFFF
GREY  = 0x8410

buf = bytearray(W*H*2)

def px(x, y, c):
    if 0 <= x < W and 0 <= y < H:
        i = (y*W+x)*2
        buf[i] = c >> 8; buf[i+1] = c & 0xff

def hline(x0, x1, y, c, t=3):
    for x in range(x0, x1+1):
        for k in range(t): px(x, y+k, c)

def vline(x, y0, y1, c, t=3):
    for y in range(y0, y1+1):
        for k in range(t): px(x+k, y, c)

def cross(cx, cy, c, s=18, t=4):
    hline(cx-s, cx+s, cy-t//2, c, t)
    vline(cx-t//2, cy-s, cy+s, c, t)

def box(cx, cy, r, c, t=2):
    hline(cx-r, cx+r, cy-r, c, t); hline(cx-r, cx+r, cy+r, c, t)
    vline(cx-r, cy-r, cy+r, c, t); vline(cx+r, cy-r, cy+r, c, t)

def flush():
    f = open(FB, "r+b")
    os.write(f.fileno(), bytes(buf))
    f.close()

def read_tap(timeout=120):
    fd = os.open(EV, os.O_RDONLY | os.O_NONBLOCK)
    ax = ay = None
    pressed = False
    t0 = time.time()
    try:
        while time.time() - t0 < timeout:
            r, _, _ = select.select([fd], [], [], 0.1)
            if not r:
                continue
            data = os.read(fd, 16*128)
            for off in range(0, len(data) - 15, 16):
                sec, usec, typ, code, val = struct.unpack_from("IIHHi", data, off)
                if typ == 3:
                    if code == 0: ax = val
                    elif code == 1: ay = val
                elif typ == 1 and code == 330:
                    if val == 1:
                        pressed = True
                    elif val == 0 and pressed:
                        return ax, ay
    finally:
        os.close(fd)
    return None, None

targets = [(40,40), (W-40,40), (40,H-40), (W-40,H-40)]
names = ["top-left", "top-right", "bottom-left", "bottom-right"]
results = []

for idx, ((cx, cy), name) in enumerate(zip(targets, names)):
    # redraw
    for i in range(len(buf)): buf[i] = 0
    # frame + progress dots
    box(W//2, H//2, 0, WHITE, 1)
    hline(6, W-7, 6, GREY, 2); hline(6, W-7, H-7, GREY, 2)
    vline(6, 6, H-7, GREY, 2); vline(W-7, 6, H-7, GREY, 2)
    for d in range(4):
        c = WHITE if d <= idx else GREY
        hline(14 + d*16, 20 + d*16, 14, c, 4)
    cross(cx, cy, WHITE)
    box(cx, cy, 30, GREY, 1)
    flush()
    print("TAP %d/4 %s (%d,%d)" % (idx+1, name, cx, cy), flush=True)
    ax, ay = read_tap(120)
    if ax is None:
        print("  timeout", flush=True)
        results.append((cx, cy, None, None))
    else:
        print("  raw=(%d,%d)" % (ax, ay), flush=True)
        results.append((cx, cy, ax, ay))
    time.sleep(2.0)   # lockout so a double-tap can't count for the next target

print("===RESULT===")
for (cx, cy, ax, ay) in results:
    print("%d,%d -> %s,%s" % (cx, cy, ax, ay), flush=True)
