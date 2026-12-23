//go:build linux

package nms

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

const PulseDirectory = "/tmp/nelvi-audio"
const PulseServer = "unix:" + PulseDirectory + "/native"
const pulseSink = "nelvi_output"

// StartPulse is invoked by the mapped session supervisor before starting the
// application. No host devices, sockets, user profile or network are used.
// A private null sink is the only output. Microphone capture is not enabled.
func StartPulse(ctx context.Context) (*exec.Cmd, error) {
	if err := os.Mkdir(PulseDirectory, 0700); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/pulseaudio", "-n", "--daemonize=no", "--use-pid-file=no", "--exit-idle-time=-1", "--disable-shm=yes", "--disallow-exit=yes", "--disallow-module-loading=yes", "--realtime=no", "--high-priority=no", "--log-target=stderr", "--load=module-null-sink sink_name="+pulseSink+" rate=48000 channels=2", "--load=module-native-protocol-unix socket="+PulseDirectory+"/native auth-anonymous=1")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/tmp", "XDG_RUNTIME_DIR=" + PulseDirectory, "PULSE_RUNTIME_PATH=" + PulseDirectory}
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if st, err := os.Lstat(PulseDirectory + "/native"); err == nil && st.Mode()&os.ModeSocket != 0 {
			return cmd, nil
		}
		select {
		case <-ctx.Done():
		case <-deadline.C:
		case <-ticker.C:
			continue
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("NMS private PulseAudio socket unavailable")
	}
}

type pulseSource struct {
	pipe  io.ReadCloser
	index uint64
	next  time.Time
}

func (s *pulseSource) ReadPCM(ctx context.Context, b []byte) (uint64, error) {
	if len(b) != PCMOutputBytes {
		return 0, errors.New("NMS frame size")
	}
	if d := time.Until(s.next); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-timer.C:
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = s.pipe.Close() })
	defer stop()
	if _, err := io.ReadFull(s.pipe, b); err != nil {
		return 0, err
	}
	now := time.Now()
	if s.next.IsZero() || now.Sub(s.next) > 20*time.Millisecond {
		s.next = now
	}
	s.next = s.next.Add(20 * time.Millisecond)
	i := s.index
	s.index += PCMFrameSamples
	return i, nil
}

// ServePulsePlayback reads only the monitor of the session's virtual output.
// Child, pipe and encoder are scoped to one admitted connection.
func ServePulsePlayback(ctx context.Context, conn io.ReadWriteCloser, serve func(PlaybackSource) error) error {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/parec", "--raw", "--device="+pulseSink+".monitor", "--format=s16le", "--rate=48000", "--channels=2", "--latency-msec=40")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/tmp", "PULSE_SERVER=" + PulseServer, "PULSE_RUNTIME_PATH=" + PulseDirectory}
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { cancel(); _ = pipe.Close(); _ = cmd.Wait() }()
	return serve(&pulseSource{pipe: pipe})
}
