package computeruse

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

var ErrRecording = errors.New("desktop recording unavailable or failed; check the configured FFmpeg executable and macOS screen recording permission")

type RecordingStatus struct {
	Active bool   `json:"active"`
	File   string `json:"file,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

type recording struct {
	process *os.Process
	done    chan struct{}
	file    string
	failed  bool // read only after done closes
}

func (r *recording) status() RecordingStatus {
	if r == nil {
		return RecordingStatus{}
	}
	select {
	case <-r.done:
		return RecordingStatus{File: r.file, Failed: r.failed}
	default:
		return RecordingStatus{Active: true, File: r.file}
	}
}

func (r *recording) stop() {
	if r == nil || !r.status().Active {
		return
	}
	_ = r.process.Signal(os.Interrupt)
	select {
	case <-r.done:
	case <-time.After(2 * time.Second):
		_ = r.process.Kill()
		<-r.done
	}
}

// Record is restricted to the local operator API. Never accept device, path
// or command arguments from a tool or browser request.
func (s *Session) Record(room, share, action string) (RecordingStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if share == "" || s.room != room || s.shareID != share {
		return RecordingStatus{}, ErrShareChanged
	}
	if s.sharedWindow != 0 {
		return RecordingStatus{}, ErrScope
	}
	switch action {
	case "record_status":
	case "record_stop":
		s.recording.stop()
	case "record_start":
		if s.recording.status().Active {
			return s.recording.status(), nil
		}
		path := os.Getenv("CSGCLAW_RECORD_FFMPEG")
		if runtime.GOOS != "darwin" || !filepath.IsAbs(path) {
			return RecordingStatus{}, ErrRecording
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return RecordingStatus{}, ErrRecording
		}
		rec, err := startRecording(path, filepath.Join(home, "Movies", "CSGClaw"), time.Now().Add(2*time.Hour))
		if err != nil {
			return RecordingStatus{}, ErrRecording
		}
		s.recording = rec
	default:
		return RecordingStatus{}, ErrScope
	}
	return s.recording.status(), nil
}

func startRecording(path, dir string, until time.Time) (*recording, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	output, err := os.CreateTemp(dir, "desktop-*.mp4")
	if err != nil {
		return nil, err
	}

	// Fragmented MP4 keeps completed fragments playable after interruption.
	// Set a second, independent upper bound even if the service exits abruptly.
	duration := strconv.FormatFloat(time.Until(until).Seconds(), 'f', 3, 64)
	cmd := exec.Command(path, "-nostdin", "-loglevel", "error",
		"-f", "avfoundation", "-capture_cursor", "1", "-framerate", "15", "-i", "Capture screen 0:none",
		"-an", "-t", duration, "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-g", "30",
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
	cmd.Env = desktopEnvironment()
	// Keep the file descriptor in the server. A server crash closes the pipe
	// instead of leaving a detached process writing to the recording.
	cmd.Stdout = struct{ io.Writer }{output}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		_ = output.Close()
		_ = os.Remove(output.Name())
		return nil, err
	}
	rec := &recording{process: cmd.Process, done: make(chan struct{}), file: output.Name()}
	go func() {
		err := cmd.Wait()
		closeErr := output.Close()
		// FFmpeg reports 255 on graceful SIGINT.
		info, statErr := os.Stat(rec.file)
		rec.failed = closeErr != nil || statErr != nil || info.Size() == 0 || (err != nil && cmd.ProcessState.ExitCode() != 255)
		close(rec.done)
	}()
	return rec, nil
}
