// rpi-recorder: touchscreen camcorder capture/record/playback UI for Pi Zero 2 W.
// Display: fbtft framebuffer /dev/fb1 (480x320, little-endian RGB565).
// Touch:   ADS7846, calibrated 2026-12-04.
// Video:   ffmpeg YUYV -> VC4 hardware H.264 (yuv420p) + 320x240 RGB565 preview.
// Audio:   arecord runs separately so it cannot stall the video pipeline;
//          PCM feeds the level meter and is written to WAV, then muxed on STOP.
package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	osignal "os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	W = 480
	H = 320

	PVX, PVY, PVW, PVH = 80, 0, 320, 240
	BAR_Y              = 240

	CAPW, CAPH = 320, 240
	FRAME_SIZE = CAPW * CAPH * 2

	AUDIO_DEV = "plughw:CARD=MS210x,DEV=0"
	GAIN_DB   = 24.0
)

type mode int

const (
	modeLive mode = iota
	modeList
	modePlay
)

var (
	fb    []byte
	touch *os.File

	frames chan []byte
	ended  chan *player

	clipsDir = envOr("CAMCORDER_CLIPS", "/var/lib/camcorder/clips")
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// ---- colour ----------------------------------------------------------------
func rgb(r, g, b uint8) uint16 {
	return uint16(r>>3)<<11 | uint16(g>>2)<<5 | uint16(b>>3)
}

var (
	colBG    = rgb(10, 10, 14)
	colPanel = rgb(22, 22, 28)
	colText  = rgb(235, 235, 235)
	colDim   = rgb(110, 110, 120)
	colGreen = rgb(40, 200, 90)
	colRed   = rgb(220, 40, 40)
	colAmber = rgb(240, 170, 30)
)

// ---- 5x7 font --------------------------------------------------------------
var font = map[rune][7]uint8{
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x11, 0x19, 0x15, 0x13, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	' ': {},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
}

func put(x, y int, c uint16) {
	if x < 0 || x >= W || y < 0 || y >= H || y < clipY0 || y >= clipY1 {
		return
	}
	i := (y*W + x) * 2
	fb[i] = byte(c)
	fb[i+1] = byte(c >> 8)
}

var fbRow = make([]byte, W*2)

func fillRect(x, y, w, h int, c uint16) {
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > W {
		w = W - x
	}
	if y+h > H {
		h = H - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	n := w * 2
	for i := 0; i < n; i += 2 {
		fbRow[i] = byte(c)
		fbRow[i+1] = byte(c >> 8)
	}
	for yy := y; yy < y+h; yy++ {
		if yy < clipY0 || yy >= clipY1 {
			continue
		}
		off := (yy*W + x) * 2
		copy(fb[off:off+n], fbRow[:n])
	}
}

func rectOutline(x, y, w, h, t int, c uint16) {
	fillRect(x, y, w, t, c)
	fillRect(x, y+h-t, w, t, c)
	fillRect(x, y, t, h, c)
	fillRect(x+w-t, y, t, h, c)
}

func drawText(s string, x, y, scale int, c uint16) {
	cx := x
	for _, r := range strings.ToUpper(s) {
		g, ok := font[r]
		if !ok {
			cx += 6 * scale
			continue
		}
		for row := 0; row < 7; row++ {
			bits := g[row]
			for col := 0; col < 5; col++ {
				if bits&(1<<(4-col)) != 0 {
					fillRect(cx+col*scale, y+row*scale, scale, scale, c)
				}
			}
		}
		cx += 6 * scale
	}
}

func textWidth(s string, scale int) int { return len([]rune(s)) * 6 * scale }

func centerIn(s string, cx, y, scale int, c uint16) {
	drawText(s, cx-textWidth(s, scale)/2, y, scale, c)
}

// ---- framebuffer -----------------------------------------------------------
func openFB() error {
	f, err := os.OpenFile("/dev/fb1", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	m, err := syscall.Mmap(int(f.Fd()), 0, W*H*2, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	fb = m
	return nil
}

func blitPreview(frame []byte) {
	for y := 0; y < CAPH; y++ {
		src := y * CAPW * 2
		dst := ((PVY+y)*W + PVX) * 2
		copy(fb[dst:dst+CAPW*2], frame[src:src+CAPW*2])
	}
}

// ---- touch -----------------------------------------------------------------
func findTouch() (string, error) {
	matches, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, p := range matches {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "ADS7846") {
			return "/dev/input/" + filepath.Base(filepath.Dir(filepath.Dir(p))), nil
		}
	}
	return "", fmt.Errorf("ADS7846 not found")
}

func mapRaw(rx, ry int) (int, int) {
	sx := 40 + int(float64(3603-ry)*0.1284)
	sy := 40 + int(float64(rx-436)*0.08302)
	if sx < 0 {
		sx = 0
	}
	if sx >= W {
		sx = W - 1
	}
	if sy < 0 {
		sy = 0
	}
	if sy >= H {
		sy = H - 1
	}
	return sx, sy
}

type tap struct{ x, y int }

// tev: 0 = press, 1 = move, 2 = release
type tev struct {
	kind int
	x, y int
}

func readTouch(ch chan<- tev) {
	f, err := os.Open(touch.Name())
	if err != nil {
		panic(err)
	}
	buf := make([]byte, 16*64)
	var ax, ay int
	down := false
	pendingPress := false
	var lastMove time.Time
	for {
		n, err := f.Read(buf)
		if err != nil {
			if err == io.EOF {
				continue
			}
			return
		}
		for off := 0; off+16 <= n; off += 16 {
			typ := binary.LittleEndian.Uint16(buf[off+8:])
			code := binary.LittleEndian.Uint16(buf[off+10:])
			val := int32(binary.LittleEndian.Uint32(buf[off+12:]))
			switch {
			case typ == 3 && code == 0:
				ax = int(val)
			case typ == 3 && code == 1:
				ay = int(val)
			case typ == 0 && code == 0: // SYN_REPORT
				if down {
					if pendingPress {
						pendingPress = false
						x, y := mapRaw(ax, ay)
						select {
						case ch <- tev{0, x, y}:
						default:
						}
						lastMove = time.Now()
					} else if time.Since(lastMove) > 40*time.Millisecond {
						x, y := mapRaw(ax, ay)
						select {
						case ch <- tev{1, x, y}:
						default:
						}
						lastMove = time.Now()
					}
				}
			case typ == 1 && code == 330: // BTN_TOUCH
				if val == 1 {
					down = true
					pendingPress = true
				} else if val == 0 && down {
					down = false
					x, y := mapRaw(ax, ay)
					select {
					case ch <- tev{2, x, y}:
					default:
					}
				}
			}
		}
	}
}

// ---- video jobs ------------------------------------------------------------
type job struct {
	cmd      *exec.Cmd
	out      io.ReadCloser
	finalize bool
}

func (j *job) Close() {
	if j == nil || j.cmd == nil {
		return
	}
	if j.out != nil {
		j.out.Close()
	}
	if j.cmd.Process != nil {
		if j.finalize {
			j.cmd.Process.Signal(os.Interrupt)
		} else {
			j.cmd.Process.Kill()
		}
	}
	done := make(chan struct{})
	go func() { j.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		if j.cmd.Process != nil {
			j.cmd.Process.Kill()
		}
		<-done
	}
	j.cmd = nil
}

func ffmpegPipe(args []string, finalize bool) (*job, error) {
	cmd := exec.Command("ffmpeg", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &job{cmd: cmd, out: out, finalize: finalize}, nil
}

func videoArgs(recPath string) []string {
	args := []string{"-hide_banner", "-loglevel", "error",
		"-fflags", "nobuffer", "-flags", "low_delay",
		"-thread_queue_size", "16",
		"-f", "v4l2", "-input_format", "yuyv422",
		"-video_size", "720x480", "-framerate", "30", "-i", "/dev/video0"}
	if recPath != "" {
		// VC4 hardware H.264. yuv420p is required: nv12 corrupts the bottom half.
		// Use MKV as the recording buffer: MP4 +faststart needs a final rewrite
		// that stalls this live two-output pipeline and wedges the codec.
		args = append(args,
			"-map", "0:v", "-c:v", "h264_v4l2m2m", "-pix_fmt", "yuv420p",
			"-b:v", "4M", "-g", "30", "-f", "matroska", recPath)
	}
	args = append(args,
		"-map", "0:v", "-vf", "scale=320:240",
		"-pix_fmt", "rgb565le", "-c:v", "rawvideo", "-f", "rawvideo", "pipe:1")
	return args
}

func playArgs(path string, ss float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-re"}
	if ss > 0 {
		args = append(args, "-ss", strconv.FormatFloat(ss, 'f', 2, 64))
	}
	args = append(args, "-i", path,
		"-vf", "scale=320:240", "-pix_fmt", "rgb565le",
		"-f", "rawvideo", "pipe:1")
	return args
}

func pumpFrames(j *job, ch chan<- []byte, onEnd func()) {
	defer func() {
		if onEnd != nil {
			onEnd()
		}
	}()
	for {
		buf := make([]byte, FRAME_SIZE)
		if _, err := io.ReadFull(j.out, buf); err != nil {
			return
		}
		select {
		case ch <- buf:
		default:
		}
	}
}

func drainFrames() {
	for {
		select {
		case <-frames:
		default:
			return
		}
	}
}

// ---- audio (separate process, never blocks video) --------------------------
var audioLevel int32 = -9000

type audioRec struct {
	mu      sync.Mutex
	arec    *exec.Cmd
	arecOut io.ReadCloser
	enc     *exec.Cmd
	encIn   io.WriteCloser
	path    string
}

func startAudio() (*audioRec, error) {
	cmd := exec.Command("arecord", "-q", "-D", AUDIO_DEV,
		"-f", "S16_LE", "-r", "48000", "-c", "2", "-t", "raw")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	a := &audioRec{arec: cmd, arecOut: out}
	go a.run()
	return a, nil
}

func rmsDB(b []byte) float64 {
	n := len(b) / 2
	if n == 0 {
		return -90
	}
	var sum float64
	for i := 0; i < n; i++ {
		s := float64(int16(binary.LittleEndian.Uint16(b[i*2:])))
		sum += s * s
	}
	r := math.Sqrt(sum/float64(n)) / 32768.0
	if r < 1e-7 {
		return -90
	}
	return 20 * math.Log10(r)
}

func (a *audioRec) run() {
	buf := make([]byte, 8192)
	smooth := -60.0
	for {
		n, err := a.arecOut.Read(buf)
		if err != nil {
			return
		}
		db := rmsDB(buf[:n]) + GAIN_DB
		if db > 0 {
			db = 0
		}
		if db < -90 {
			db = -90
		}
		smooth = smooth*0.6 + db*0.4
		atomic.StoreInt32(&audioLevel, int32(smooth*100))

		a.mu.Lock()
		if a.encIn != nil {
			a.encIn.Write(buf[:n])
		}
		a.mu.Unlock()
	}
}

func (a *audioRec) Close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	in := a.encIn
	enc := a.enc
	a.encIn = nil
	a.enc = nil
	a.mu.Unlock()
	if in != nil {
		in.Close()
	}
	if enc != nil {
		enc.Wait()
	}
	if a.arec != nil && a.arec.Process != nil {
		a.arec.Process.Kill()
		a.arec.Wait()
		a.arec = nil
	}
}

// startFile starts encoding the live PCM to an ADTS AAC file.
func (a *audioRec) startFile(path string) error {
	enc := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "s16le", "-ar", "48000", "-ac", "2", "-i", "pipe:0",
		"-af", "volume="+strconv.FormatFloat(GAIN_DB, 'f', 0, 64)+"dB",
		"-c:a", "aac", "-b:a", "128k", "-f", "adts", path)
	in, err := enc.StdinPipe()
	if err != nil {
		return err
	}
	if err := enc.Start(); err != nil {
		return err
	}
	a.mu.Lock()
	a.enc = enc
	a.encIn = in
	a.path = path
	a.mu.Unlock()
	return nil
}

func (a *audioRec) stopFile() {
	a.mu.Lock()
	in := a.encIn
	enc := a.enc
	a.encIn = nil
	a.enc = nil
	a.mu.Unlock()
	if in != nil {
		in.Close()
	}
	if enc != nil {
		enc.Wait()
	}
}

// ---- state -----------------------------------------------------------------
var (
	curMode   = modeLive
	live      *job
	pl        *player
	audio     *audioRec
	recording  bool
	saving     bool
	statusOnly bool
	lastTap    = "-"
	status    = "READY"
	signal    bool
	clips      []string
	listOffset int
	curClip    string
	clipBase   string
)

// clip window used so partially-scrolled rows are cut off cleanly
var clipY0, clipY1 = 0, H

// All capture lifecycle work is serialised on this worker goroutine so the UI
// thread never blocks on process start/stop (ffmpeg can take ~2s to exit).
var uiDirty = make(chan struct{}, 1)

var capQ = make(chan func(), 16)

func init() {
	go func() {
		for f := range capQ {
			f()
		}
	}()
}

func enqueue(f func()) {
	select {
	case capQ <- f:
	default:
	}
}

func listClips() []string {
	var all []string
	for _, pat := range []string{"*.mp4", "*.mkv", "*.mjpeg"} {
		m, _ := filepath.Glob(filepath.Join(clipsDir, pat))
		for _, p := range m {
			b := filepath.Base(p)
			if strings.Contains(b, "_v.mkv") || strings.Contains(b, "_v.mp4") ||
				strings.Contains(b, "_a.wav") || strings.Contains(b, "_a.aac") ||
				strings.Contains(b, ".tmp.") {
				continue
			}
			if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
				continue
			}
			all = append(all, p)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(all)))
	return all
}

var liveMu sync.Mutex

func stopLive() {
	liveMu.Lock()
	j := live
	live = nil
	liveMu.Unlock()
	if j != nil {
		j.Close()
	}
}

// ---- playback --------------------------------------------------------------
type player struct {
	path   string
	dur    float64
	frames int
	paused bool
	done   bool
	job    *job
}

func ffprobeDuration(path string) float64 {
	out, err := exec.Command("ffprobe", "-v", "error",
		"-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ffprobe:", err)
		return 0
	}
	s := strings.TrimSpace(string(out))
	d, err := strconv.ParseFloat(s, 64)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ffprobe duration:", s)
		return 0
	}
	return d
}

func stopPlayback() {
	if pl != nil {
		if pl.job != nil {
			pl.job.Close()
		}
		pl = nil
	}
}

func startPlaybackAt(path string, ss float64) {
	opening := curMode != modePlay
	stopLive()
	stopPlayback()
	drainFrames()
	dur := ffprobeDuration(path)
	j, err := ffmpegPipe(playArgs(path, ss), false)
	if err != nil {
		enterList()
		return
	}
	if opening {
		// clear the stale list graphics before the first frame arrives
		fillRect(PVX, PVY, PVW, PVH, colBG)
	}
	p := &player{path: path, dur: dur, frames: int(ss * 30), job: j}
	pl = p
	curClip = path
	curMode = modePlay
	status = "PLAY"
	go pumpFrames(j, frames, func() {
		if pl == p {
			select {
			case ended <- p:
			default:
			}
		}
	})
}

func play(path string) {
	curClip = path
	curMode = modePlay
	status = "PLAY"
	fillRect(PVX, PVY, PVW, PVH, colBG)
	enqueue(func() { startPlaybackAt(path, 0) })
}

func (p *player) elapsed() float64 {
	if p == nil {
		return 0
	}
	e := float64(p.frames) / 30.0
	if p.dur > 0 && e > p.dur {
		e = p.dur
	}
	return e
}

func fmtTime(s float64) string {
	if s < 0 {
		s = 0
	}
	m := int(s) / 60
	sec := int(s) % 60
	return fmt.Sprintf("%d:%02d", m, sec)
}

func startLive(record bool) {
	stopLive()
	stopPlayback()
	drainFrames()

	path := ""
	if record {
		os.MkdirAll(clipsDir, 0755)
		clipBase = filepath.Join(clipsDir, "clip_"+time.Now().Format("20060102_150405"))
		path = clipBase + "_v.mkv"
	}
	j, err := ffmpegPipe(videoArgs(path), path != "")
	if err != nil {
		status = "CAP ERR"
		signal = false
		recording = false
		return
	}
	live = j
	signal = true
	recording = record
	curMode = modeLive
	if record {
		status = "REC"
		if audio != nil {
			audio.startFile(clipBase + "_a.aac")
		}
	} else {
		status = "READY"
	}
	go pumpFrames(j, frames, nil)
}

func startRecordingAsync() {
	stopLive()
	stopPlayback()
	drainFrames()
	j, err := ffmpegPipe(videoArgs(clipBase+"_v.mkv"), true)
	if err != nil {
		status = "CAP ERR"
		signal = false
		recording = false
		return
	}
	liveMu.Lock()
	live = j
	liveMu.Unlock()
	signal = true
	go pumpFrames(j, frames, nil)
}

func stopRecordingAsync() {
	stopLive()
	if audio != nil {
		audio.stopFile()
	}
	v := clipBase + "_v.mkv"
	a := clipBase + "_a.aac"
	final := clipBase + ".mp4"
	tmp := clipBase + ".tmp.mp4"

	// Bring the preview back immediately, before the mux.
	j, err := ffmpegPipe(videoArgs(""), false)
	if err == nil {
		liveMu.Lock()
		live = j
		liveMu.Unlock()
		signal = true
		go pumpFrames(j, frames, nil)
	}

	// Mux to a temp name and rename on success: a partial file never appears
	// as a finished clip. On failure keep _v.mkv/_a.aac for boot recovery.
	if err := mux(v, a, tmp); err == nil {
		os.Rename(tmp, final)
		os.Remove(v)
		os.Remove(a)
		if fileExists(final) {
			ensureThumb(final)
		}
	} else {
		os.Remove(tmp)
	}
	clips = listClips()
	saving = false
	status = "READY"
	select {
	case uiDirty <- struct{}{}:
	default:
	}
}

// toggleRecord flips REC/STOP without blocking the UI thread.
func toggleRecord() {
	if saving {
		return
	}
	if recording {
		recording = false
		status = "SAVING"
		saving = true
		statusOnly = true
		go stopRecordingAsync()
		return
	}
	os.MkdirAll(clipsDir, 0755)
	clipBase = filepath.Join(clipsDir, "clip_"+time.Now().Format("20060102_150405"))
	recording = true
	status = "REC"
	if audio != nil {
		audio.startFile(clipBase + "_a.aac")
	}
	statusOnly = true
	go startRecordingAsync()
}

func mux(video, audioPath, out string) error {
	args := []string{"-y", "-hide_banner", "-loglevel", "error",
		"-i", video, "-i", audioPath, "-c:v", "copy"}
	if strings.HasSuffix(audioPath, ".wav") {
		// legacy WAV: encode once
		args = append(args, "-af", "volume="+strconv.FormatFloat(GAIN_DB, 'f', 0, 64)+"dB",
			"-c:a", "aac", "-b:a", "128k")
	} else {
		args = append(args, "-c:a", "copy")
	}
	args = append(args, "-shortest", out)
	cmd := exec.Command("ffmpeg", args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(600 * time.Second):
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
		<-done
		return fmt.Errorf("mux timeout")
	}
}

func enterList() {
	enqueue(func() {
		stopLive()
		stopPlayback()
		drainFrames()
	})
	clips = listClips()
	listOffset = 0
	curMode = modeList
	status = "CLIPS"
	signal = false
}

// ---- UI --------------------------------------------------------------------
func drawMeter() {
	const mx, my, mw, mh = 10, 241, 220, 8
	fillRect(mx, my, mw, mh, rgb(45, 45, 45))
	rectOutline(mx, my, mw, mh, 1, colDim)
	db := float64(atomic.LoadInt32(&audioLevel)) / 100.0
	if math.IsInf(db, 0) || math.IsNaN(db) || db < -60 {
		db = -60
	}
	if db > 0 {
		db = 0
	}
	w := int((db + 60) / 60 * float64(mw-2))
	for i := 0; i < w; i++ {
		frac := float64(i) / float64(mw-2)
		c := colGreen
		if frac > 0.82 {
			c = colRed
		} else if frac > 0.62 {
			c = colAmber
		}
		fillRect(mx+1+i, my+1, 1, mh-2, c)
	}
	drawText("AUD", mx+mw+6, my+1, 1, colDim)
}

func playIcon(x, y, s int, c uint16) {
	for i := 0; i < s; i++ {
		fillRect(x+i, y+i/2, 1, s-i, c)
	}
}

func button(x, y, w, h int, label string, scale int, c uint16) {
	fillRect(x, y, w, h, rgb(52, 52, 62))
	rectOutline(x, y, w, h, 3, c)
	centerIn(label, x+w/2, y+(h-7*scale)/2, scale, c)
}

func seekRel(d float64) {
	if pl == nil {
		return
	}
	ss := pl.elapsed() + d
	if ss < 0 {
		ss = 0
	}
	if pl.dur > 0 && ss > pl.dur-0.5 {
		ss = pl.dur - 0.5
	}
	if ss < 0 {
		ss = 0
	}
	path := pl.path
	enqueue(func() { startPlaybackAt(path, ss) })
}

func togglePause() {
	if pl == nil {
		return
	}
	if pl.done {
		startPlaybackAt(pl.path, 0)
		return
	}
	if pl.job == nil || pl.job.cmd == nil || pl.job.cmd.Process == nil {
		return
	}
	if pl.paused {
		pl.job.cmd.Process.Signal(syscall.SIGCONT)
		pl.paused = false
		status = "PLAY"
	} else {
		pl.job.cmd.Process.Signal(syscall.SIGSTOP)
		pl.paused = true
		status = "PAUSE"
	}
}

func drawProgress() {
	const px, py, pw, ph = 20, BAR_Y + 6, 440, 10
	fillRect(px, py, pw, ph, rgb(45, 45, 45))
	rectOutline(px, py, pw, ph, 1, colDim)
	if pl == nil {
		return
	}
	el := pl.elapsed()
	if scrubbing {
		el = scrubPos
	}
	frac := 0.0
	if pl.dur > 0 {
		frac = el / pl.dur
	}
	if pl.done {
		frac = 1
	}
	if frac > 1 {
		frac = 1
	}
	if frac > 0 {
		fillRect(px+1, py+1, int(float64(pw-2)*frac), ph-2, colGreen)
	}
	fillRect(20, BAR_Y+19, W-40, 9, colPanel)
	var t string
	if pl.dur > 0 {
		t = fmt.Sprintf("%s / %s", fmtTime(el), fmtTime(pl.dur))
	} else {
		t = fmt.Sprintf("%s / --:--", fmtTime(el))
	}
	centerIn(t, W/2, BAR_Y+19, 1, colText)
}

func drawRow(idx, y int) {
	name := strings.TrimSuffix(filepath.Base(clips[idx]), filepath.Ext(clips[idx]))
	name = strings.TrimPrefix(name, "clip_")
	fillRect(20, y, 440, 50, rgb(34, 34, 42))
	rectOutline(20, y, 440, 50, 2, colDim)
	playIcon(34, y+12, 24, colGreen)
	drawText(name, 70, y+8, 2, colText)
	if fi, err := os.Stat(clips[idx]); err == nil {
		drawText(fmt.Sprintf("%d MB", fi.Size()/1048576), 70, y+28, 1, colDim)
	}
}

func drawRecFrame() {
	if !recording {
		return
	}
	const t = 3
	fillRect(PVX, PVY, PVW, t, colRed)
	fillRect(PVX, PVY+PVH-t, PVW, t, colRed)
	fillRect(PVX, PVY, t, PVH, colRed)
	fillRect(PVX+PVW-t, PVY, t, PVH, colRed)
}

func drawStatus() {
	fillRect(0, 0, PVX, BAR_Y, colBG)
	sc := colText
	if recording {
		sc = colRed
	}
	drawText(status, 6, 6, 2, sc)
	drawText(lastTap, 6, 30, 1, colDim)
	drawText(fmt.Sprintf("CLIPS %d", len(clips)), 6, 46, 1, colDim)
	drawText("TAP", 6, 62, 1, colDim)
	drawText("PREVIEW", 6, 72, 1, colDim)
	drawText("FOR", 6, 82, 1, colDim)
	drawText("CLIPS", 6, 92, 1, colDim)
	if recording {
		fillRect(W-24, 6, 14, 14, colRed)
	} else {
		fillRect(W-24, 6, 14, 14, colPanel)
	}
	drawRecFrame()
}

func drawUI() {
	if curMode == modePlay {
		// keep the frozen video frame; only clear the side margins
		fillRect(0, 0, PVX, H, colBG)
		fillRect(PVX+PVW, 0, W-(PVX+PVW), H, colBG)
	} else {
		fillRect(0, 0, W, H, colBG)
	}

	switch curMode {
	case modeLive:
		if !signal {
			fillRect(PVX, PVY, PVW, PVH, colPanel)
			centerIn("NO SIGNAL", PVX+PVW/2, PVY+PVH/2-7, 2, colDim)
		}
		rectOutline(PVX, PVY, PVW, PVH, 2, colDim)
		sc := colText
		if recording {
			sc = colRed
		}
		drawText(status, 6, 6, 2, sc)
		drawText(lastTap, 6, 30, 1, colDim)
		drawText(fmt.Sprintf("CLIPS %d", len(clips)), 6, 46, 1, colDim)
		drawText("TAP", 6, 62, 1, colDim)
		drawText("PREVIEW", 6, 72, 1, colDim)
		drawText("FOR", 6, 82, 1, colDim)
		drawText("CLIPS", 6, 92, 1, colDim)

		fillRect(0, BAR_Y, W/2, H-BAR_Y, colPanel)
		fillRect(W/2, BAR_Y, W/2, H-BAR_Y, colPanel)
		rectOutline(10, BAR_Y+10, W/2-20, H-BAR_Y-20, 3, colGreen)
		rectOutline(W/2+10, BAR_Y+10, W/2-20, H-BAR_Y-20, 3, colRed)
		centerIn("REC", W/4, BAR_Y+32, 4, colGreen)
		centerIn("STOP", 3*W/4, BAR_Y+32, 4, colRed)
		if recording {
			fillRect(W-24, 6, 14, 14, colRed)
		}
		drawMeter()
		drawRecFrame()

	case modeList:
		drawText("CLIPS", 20, 12, 3, colText)
		if len(clips) == 0 {
			centerIn("NO CLIPS", W/2, 140, 2, colDim)
		}
		const rowH = 56
		maxOff := (len(clips) - 3) * rowH
		if maxOff < 0 {
			maxOff = 0
		}
		if listOffset > maxOff {
			listOffset = maxOff
		}
		first := listOffset / rowH
		frac := listOffset % rowH
		if len(clips) > 0 {
			end := first + 3
			if end > len(clips) {
				end = len(clips)
			}
			drawText(fmt.Sprintf("%d-%d / %d", first+1, end, len(clips)), 296, 20, 2, colDim)
			if len(clips) > 3 {
				const sbX, sbY, sbW, sbH = 466, 48, 6, 184
				fillRect(sbX, sbY, sbW, sbH, rgb(45, 45, 45))
				thumbH := sbH * 3 / len(clips)
				if thumbH < 16 {
					thumbH = 16
				}
				off := 0
				if maxOff > 0 {
					off = listOffset * (sbH - thumbH) / maxOff
				}
				fillRect(sbX, sbY+off, sbW, thumbH, colDim)
			}
		}
		clipY0, clipY1 = 48, 240
		for i := 0; i <= 4; i++ {
			idx := first + i
			if idx >= len(clips) {
				break
			}
			drawRow(idx, 48+i*rowH-frac)
		}
		clipY0, clipY1 = 0, H
		rectOutline(20, 240, 140, 64, 3, colDim)
		centerIn("UP", 90, 258, 3, colText)
		rectOutline(170, 240, 140, 64, 3, colDim)
		centerIn("DOWN", 240, 258, 3, colText)
		rectOutline(320, 240, 140, 64, 3, colRed)
		centerIn("BACK", 390, 258, 3, colRed)

	case modePlay:
		rectOutline(PVX, PVY, PVW, PVH, 2, colDim)
		sc := colText
		if pl != nil && pl.paused {
			sc = colAmber
		}
		drawText(status, 6, 6, 2, sc)
		drawText(strings.TrimPrefix(filepath.Base(curClip), "clip_"), 6, 30, 1, colDim)

		fillRect(0, BAR_Y, W, H-BAR_Y, colPanel)
		drawProgress()
		plabel, pcol := "PAUSE", colAmber
		if pl != nil && pl.done {
			plabel, pcol = "REPLAY", colGreen
		} else if pl != nil && pl.paused {
			plabel, pcol = "PLAY", colGreen
		}
		button(5, BAR_Y+30, 90, 46, "BACK", 2, colText)
		button(100, BAR_Y+30, 90, 46, "-10", 3, colText)
		button(195, BAR_Y+30, 90, 46, plabel, 2, pcol)
		button(290, BAR_Y+30, 90, 46, "+10", 3, colText)
		button(385, BAR_Y+30, 90, 46, "RESTART", 2, colText)
	}
}

func hit(x, y, bx, by, bw, bh int) bool {
	const inset = 12
	return x >= bx+inset && x < bx+bw-inset && y >= by+inset && y < by+bh-inset
}

func handleTap(t tap) {
	lastTap = fmt.Sprintf("TAP %d,%d", t.x, t.y)

	switch curMode {
	case modeLive:
		if hit(t.x, t.y, 0, BAR_Y, W/2, H-BAR_Y) {
			toggleRecord()
		} else if hit(t.x, t.y, W/2, BAR_Y, W/2, H-BAR_Y) {
			if recording {
				toggleRecord()
			}
		} else if t.y < BAR_Y {
			enterList()
		}

	case modeList:
		maxOff := (len(clips) - 3) * 56
		if maxOff < 0 {
			maxOff = 0
		}
		if hit(t.x, t.y, 20, 240, 140, 64) {
			listOffset -= 56
			if listOffset < 0 {
				listOffset = 0
			}
		} else if hit(t.x, t.y, 170, 240, 140, 64) {
			listOffset += 56
			if listOffset > maxOff {
				listOffset = maxOff
			}
		} else if hit(t.x, t.y, 320, 240, 140, 64) {
			startLive(false)
		} else if t.y >= 48 && t.y < 240 {
			idx := (t.y - 48 + listOffset) / 56
			if idx >= 0 && idx < len(clips) {
				play(clips[idx])
			}
		}

	case modePlay:
		if pl == nil {
			enterList()
			return
		}
		switch {
		case t.y >= BAR_Y && t.y < BAR_Y+26:
			if pl.dur > 0 {
				frac := float64(t.x-20) / 440.0
				if frac < 0 {
					frac = 0
				}
				if frac > 1 {
					frac = 1
				}
				path, ss := pl.path, frac*pl.dur
				enqueue(func() { startPlaybackAt(path, ss) })
			}
		case hit(t.x, t.y, 5, BAR_Y+30, 90, 46):
			enterList()
		case hit(t.x, t.y, 100, BAR_Y+30, 90, 46):
			seekRel(-10)
		case hit(t.x, t.y, 195, BAR_Y+30, 90, 46):
			togglePause()
		case hit(t.x, t.y, 290, BAR_Y+30, 90, 46):
			seekRel(10)
		case hit(t.x, t.y, 385, BAR_Y+30, 90, 46):
			path := pl.path
			enqueue(func() { startPlaybackAt(path, 0) })
		}
	}
}

var (
	dragX, dragY   int
	pressX, pressY int
	dragMoved      int
	dragAcc        int
	dragT0         time.Time
	dragActive     bool
	scrubbing      bool
	scrubPos       float64
)

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// handleEvent turns press/move/release into taps and drag-scrolling.
// Returns true when the UI needs a redraw.
func scrollBy(d int) {
	maxOff := (len(clips) - 3) * 56
	if maxOff < 0 {
		maxOff = 0
	}
	no := listOffset + d
	if no < 0 {
		no = 0
	}
	if no > maxOff {
		no = maxOff
	}
	listOffset = no
}

func fracAt(x int) float64 {
	f := float64(x-20) / 440.0
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	return f
}

func handleEvent(e tev) bool {
	switch e.kind {
	case 0: // press
		dragX, dragY = e.x, e.y
		pressX, pressY = e.x, e.y
		dragMoved = 0
		dragT0 = time.Now()
		dragActive = true
		if curMode == modePlay && pl != nil && pl.dur > 0 &&
			e.y >= BAR_Y && e.y < BAR_Y+26 {
			scrubbing = true
			scrubPos = fracAt(e.x) * pl.dur
			return true
		}
		return false
	case 1: // move
		if !dragActive {
			return false
		}
		if scrubbing && pl != nil && pl.dur > 0 {
			scrubPos = fracAt(e.x) * pl.dur
			return true
		}
		dy := e.y - dragY
		dragMoved += absInt(dy) + absInt(e.x-dragX)
		dragX, dragY = e.x, e.y
		if curMode == modeList && absInt(dy) >= 1 {
			scrollBy(-dy)
			return true
		}
		return false
	case 2: // release
		if !dragActive {
			return false
		}
		dragActive = false
		if scrubbing && pl != nil && pl.dur > 0 {
			scrubbing = false
			pos := fracAt(e.x) * pl.dur
			path := pl.path
			enqueue(func() { startPlaybackAt(path, pos) })
			return true
		}
		// Fallback for sparse touch reporting: use the press -> release travel.
		dist := absInt(e.x-pressX) + absInt(e.y-pressY)
		if dragMoved < 40 && dist > 30 {
			if curMode == modeList {
				scrollBy(pressY - e.y)
				return true
			}
			return false
		}
		if dragMoved < 40 && time.Since(dragT0) < 1500*time.Millisecond {
			handleTap(tap{e.x, e.y})
			return true
		}
		return false
	}
	return false
}

// ---- HTTP offload ----------------------------------------------------------
func basicAuth(user, pass string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="camcorder"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func thumbPath(clip string) string { return clip + ".jpg" }

func ensureThumb(clip string) {
	thumb := thumbPath(clip)
	if fi, err := os.Stat(thumb); err == nil {
		if ci, err := os.Stat(clip); err == nil && fi.ModTime().After(ci.ModTime()) {
			return
		}
	}
	exec.Command("ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-ss", "0.5", "-i", clip, "-frames:v", "1",
		"-vf", "scale=160:-2", "-q:v", "5", thumb).Run()
}

func generateThumbs() {
	for _, c := range listClips() {
		ensureThumb(c)
	}
}

func renderIndex(w http.ResponseWriter) {
	clips := listClips()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>camcorder</title>
<style>
body{background:#111;color:#eee;font-family:system-ui,sans-serif;margin:0;padding:20px}
h1{font-size:20px;margin:0 0 4px}a{color:#6cf;text-decoration:none}
ul{padding:0;margin:16px 0;list-style:none}
.row{display:flex;gap:14px;align-items:center;border-bottom:1px solid #333;padding:10px 0}
.meta{color:#888;font-size:12px}
.thumb{width:160px;border:1px solid #333;border-radius:6px;display:block}
.ph{width:160px;height:120px;display:flex;align-items:center;justify-content:center;
background:#1c1c22;border:1px solid #333;border-radius:6px;font-size:32px;color:#444}
.info{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis}
button{background:#a22;color:#fff;border:0;padding:6px 10px;border-radius:4px}
.live{width:320px;max-width:100%;image-rendering:pixelated;border:1px solid #333;border-radius:6px}
</style></head><body><h1>camcorder</h1>`)
	fmt.Fprintf(w, `<p class="meta">%d clip(s)</p>`, len(clips))
	io.WriteString(w, `<img class="live" src="/stream.mjpg" alt="live"><ul>`)
	for _, c := range clips {
		name := filepath.Base(c)
		size := int64(0)
		if fi, err := os.Stat(c); err == nil {
			size = fi.Size()
		}
		io.WriteString(w, `<li><div class="row">`)
		if fileExists(thumbPath(c)) {
			fmt.Fprintf(w, `<a href="/play/%s"><img class="thumb" src="/thumb/%s" alt=""></a>`,
				html.EscapeString(name), html.EscapeString(name))
		} else {
			fmt.Fprintf(w, `<a href="/play/%s"><span class="ph">&#9654;</span></a>`, html.EscapeString(name))
		}
		fmt.Fprintf(w, `<div class="info"><a href="/play/%s">%s</a><br><span class="meta">%.1f MB</span></div>`,
			html.EscapeString(name), html.EscapeString(name), float64(size)/1048576)
		fmt.Fprintf(w, `<a href="/clips/%s">download</a>`, html.EscapeString(name))
		fmt.Fprintf(w, `<form method="post" action="/delete" onsubmit="return confirm('Delete %s?')">`+
			`<input type="hidden" name="name" value="%s"><button>delete</button></form>`,
			html.EscapeString(name), html.EscapeString(name))
		io.WriteString(w, `</div></li>`)
	}
	io.WriteString(w, `</ul></body></html>`)
}

func ensureCert(dir string) (string, string, error) {
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")
	if fileExists(certPath) && fileExists(keyPath) {
		return certPath, keyPath, nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "camcorder"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"camcorder", "localhost"},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

var latestFrame atomic.Value // []byte, most recent RGB565 preview frame
var latestJPEG atomic.Value  // []byte, 5 fps JPEG for the MJPEG stream
var streamClients int32

func frameRGBA(frame []byte) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, CAPW, CAPH))
	for y := 0; y < CAPH; y++ {
		for x := 0; x < CAPW; x++ {
			i := (y*CAPW + x) * 2
			c := uint16(frame[i]) | uint16(frame[i+1])<<8
			img.SetRGBA(x, y, color.RGBA{
				uint8((c>>11)&0x1f) << 3,
				uint8((c>>5)&0x3f) << 2,
				uint8(c&0x1f) << 3,
				255,
			})
		}
	}
	return img
}

func encodeFrameJPEG(frame []byte) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, frameRGBA(frame), &jpeg.Options{Quality: 70}); err != nil {
		return nil
	}
	return b.Bytes()
}

func snapshotJPEG(w io.Writer) bool {
	v := latestFrame.Load()
	if v == nil {
		return false
	}
	jpg := encodeFrameJPEG(v.([]byte))
	if jpg == nil {
		return false
	}
	_, err := w.Write(jpg)
	return err == nil
}

// startStreamEncoder encodes the latest preview frame at 5 fps, but only while
// at least one MJPEG client is connected.
func startStreamEncoder() {
	go func() {
		for range time.Tick(200 * time.Millisecond) {
			if atomic.LoadInt32(&streamClients) == 0 {
				continue
			}
			v := latestFrame.Load()
			if v == nil {
				continue
			}
			if jpg := encodeFrameJPEG(v.([]byte)); jpg != nil {
				latestJPEG.Store(jpg)
			}
		}
	}()
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		renderIndex(w)
	})
	mux.HandleFunc("/clips/", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		p, ok := clipPath(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeFile(w, r, p)
	})
	mux.HandleFunc("/play/", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		p, ok := clipPath(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", "inline")
		http.ServeFile(w, r, p)
	})
	mux.HandleFunc("/thumb/", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		p := filepath.Join(clipsDir, name+".jpg")
		if !strings.HasPrefix(p, clipsDir) || !fileExists(p) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=60")
		http.ServeFile(w, r, p)
	})
	mux.HandleFunc("/stream.mjpg", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&streamClients, 1)
		defer atomic.AddInt32(&streamClients, -1)
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		w.Header().Set("Cache-Control", "no-store")
		fl, _ := w.(http.Flusher)
		for {
			if v := latestJPEG.Load(); v != nil {
				jpg := v.([]byte)
				fmt.Fprintf(w, "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpg))
				if _, err := w.Write(jpg); err != nil {
					return
				}
				io.WriteString(w, "\r\n")
				if fl != nil {
					fl.Flush()
				}
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	mux.HandleFunc("/snapshot.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		if !snapshotJPEG(w) {
			http.Error(w, "no signal", http.StatusServiceUnavailable)
		}
	})
	mux.HandleFunc("/delete", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		name := filepath.Base(r.FormValue("name"))
		if name != "" && name != "." {
			os.Remove(filepath.Join(clipsDir, name))
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"recording": recording,
			"saving":    saving,
			"clips":     len(listClips()),
		})
	})
	return mux
}

func clipPath(name string) (string, bool) {
	if name == "" || name == "." || name == "/" {
		return "", false
	}
	p := filepath.Join(clipsDir, name)
	if !strings.HasPrefix(p, clipsDir) {
		return "", false
	}
	if !fileExists(p) {
		return "", false
	}
	return p, true
}

func startHTTP() {
	pass := os.Getenv("CAMCORDER_PASS")
	if pass == "" {
		fmt.Fprintln(os.Stderr, "http: CAMCORDER_PASS not set, server disabled")
		return
	}
	user := envOr("CAMCORDER_USER", "camcorder")
	handler := basicAuth(user, pass, newMux())
	startStreamEncoder()

	if addr := os.Getenv("CAMCORDER_HTTPS"); addr != "" {
		dir := envOr("CAMCORDER_CERT_DIR", "/var/lib/camcorder")
		cert, key, err := ensureCert(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tls cert:", err)
		} else {
			go func() {
				fmt.Fprintf(os.Stderr, "https: listening on %s\n", addr)
				if err := http.ListenAndServeTLS(addr, cert, key, handler); err != nil {
					fmt.Fprintln(os.Stderr, "https:", err)
				}
			}()
		}
	}
	if addr := os.Getenv("CAMCORDER_HTTP"); addr != "" {
		go func() {
			fmt.Fprintf(os.Stderr, "http: listening on %s\n", addr)
			if err := http.ListenAndServe(addr, handler); err != nil {
				fmt.Fprintln(os.Stderr, "http:", err)
			}
		}()
	}
}

// recoverRecordings salvages _v.mkv/_a.aac pairs left by a crash or power cut,
// and removes temps whose final clip already exists.
func recoverRecordings() {
	vs, _ := filepath.Glob(filepath.Join(clipsDir, "*_v.mkv"))
	for _, v := range vs {
		base := strings.TrimSuffix(v, "_v.mkv")
		final := base + ".mp4"
		if fi, err := os.Stat(final); err == nil && fi.Size() > 0 {
			os.Remove(v)
			os.Remove(base + "_a.aac")
			os.Remove(base + "_a.wav")
			continue
		}
		a := base + "_a.aac"
		if !fileExists(a) {
			a = base + "_a.wav"
		}
		if !fileExists(a) {
			continue
		}
		tmp := base + ".tmp.mp4"
		if err := mux(v, a, tmp); err != nil {
			os.Remove(tmp)
			continue
		}
		os.Rename(tmp, final)
		os.Remove(v)
		os.Remove(a)
		ensureThumb(final)
	}
}

func main() {
	if err := openFB(); err != nil {
		fmt.Fprintln(os.Stderr, "fb:", err)
		os.Exit(1)
	}
	dev, err := findTouch()
	if err != nil {
		fmt.Fprintln(os.Stderr, "touch:", err)
		os.Exit(1)
	}
	touch, err = os.Open(dev)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open touch:", err)
		os.Exit(1)
	}

	taps := make(chan tev, 16)
	frames = make(chan []byte, 2)
	ended = make(chan *player, 1)
	go readTouch(taps)

	if a, err := startAudio(); err == nil {
		audio = a
	}

	// Kill children on service stop so the capture device is released.
	sigc := make(chan os.Signal, 1)
	osignal.Notify(sigc, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigc
		stopLive()
		stopPlayback()
		if audio != nil {
			audio.Close()
		}
		os.Exit(0)
	}()

	startHTTP()

	clips = listClips()
	go generateThumbs()
	go recoverRecordings()
	startLive(false)

	meterTick := time.NewTicker(100 * time.Millisecond)
	drawUI()
	for {
		select {
		case t := <-taps:
			if handleEvent(t) {
				if statusOnly {
					statusOnly = false
					drawStatus()
				} else {
					drawUI()
				}
			}
		case <-uiDirty:
			if curMode == modeLive {
				drawStatus()
			}
		case f := <-frames:
			if curMode == modeLive || curMode == modePlay {
				if curMode == modeLive {
					latestFrame.Store(f)
				}
				blitPreview(f)
				if curMode == modeLive {
					drawRecFrame()
				}
				if curMode == modePlay && pl != nil && !pl.paused {
					pl.frames++
				}
			}
		case <-meterTick.C:
			if curMode == modeLive {
				drawMeter()
			} else if curMode == modePlay && pl != nil {
				drawProgress()
			}
		case p := <-ended:
			if curMode == modePlay && pl == p {
				p.done = true
				p.paused = true
				if p.dur > 0 {
					p.frames = int(p.dur * 30)
				}
				status = "END"
				drawUI()
			}
		}
	}
}

