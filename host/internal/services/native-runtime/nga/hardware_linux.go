//go:build linux

package nga

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"

	"nelvi.host/internal/services/native-runtime/common"
)

var ErrDevice = common.ErrRenderNode
var ErrHardwareUnavailable = errors.New("native graphics: hardware renderer unavailable")

// RenderNodeIdentity must originate from the trusted manager's exact-device
// proof. It is not a request, a manifest field, or an authorization itself.
// This layer never discovers a device or opens an application-supplied path.
type RenderNodeIdentity = common.RenderNodeIdentity

// The device implementation exists only in the narrowly scoped native NWC
// build. The manager/host remain CGO-free. All driver calls use one OS thread.
type graphicsDevice interface {
	compose(context.Context, *common.Budget, uint32, uint32, []prepared, []byte) error
	observation() BackendObservation
	close() error
}

var openGraphicsDevice func(int, RenderNodeIdentity) (graphicsDevice, error)

type hardwareJob struct {
	ctx    context.Context
	scene  Scene
	damage []common.Rect
	reply  chan hardwareResult
}
type hardwareResult struct {
	image *common.Lease
	err   error
}
type hardware struct {
	mu       sync.Mutex
	budget   *common.Budget
	jobs     chan hardwareJob
	done     chan error
	obs      BackendObservation
	closed   bool
	onStall  func()
	closeErr error
}

// NewHardware duplicates a manager-provided, already verified read/write FD.
// The caller retains the original FD. No GPU is selected by this function.
func NewHardware(b *common.Budget, file *os.File, expected RenderNodeIdentity, onStall func()) (Renderer, error) {
	if b == nil || file == nil || onStall == nil {
		return nil, ErrDevice
	}
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, ErrDevice
	}
	fd := -1
	err = raw.Control(func(f uintptr) {
		if common.VerifyRenderFD(int(f), expected) != nil {
			return
		}
		v, _, e := syscall.Syscall(syscall.SYS_FCNTL, f, syscall.F_DUPFD_CLOEXEC, 0)
		if e == 0 {
			fd = int(v)
		}
	})
	if err != nil || fd < 0 {
		if fd >= 0 {
			_ = syscall.Close(fd)
		}
		return nil, ErrDevice
	}
	if common.VerifyRenderFD(fd, expected) != nil {
		_ = syscall.Close(fd)
		return nil, ErrDevice
	}
	if openGraphicsDevice == nil {
		_ = syscall.Close(fd)
		return nil, ErrHardwareUnavailable
	}
	return startHardware(b, func() (graphicsDevice, error) { return openGraphicsDevice(fd, expected) }, func() { _ = syscall.Close(fd) }, onStall)
}

func startHardware(b *common.Budget, open func() (graphicsDevice, error), release func(), onStall func()) (Renderer, error) {
	h := &hardware{budget: b, jobs: make(chan hardwareJob), done: make(chan error, 1), onStall: onStall}
	initialized := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		device, err := open()
		if err != nil {
			release()
			initialized <- err
			return
		}
		if err = verifyDevice(device); err != nil {
			err = errors.Join(err, device.close())
			release()
			initialized <- err
			return
		}
		h.obs = device.observation()
		if h.obs.Name != "hardware" {
			err = errors.Join(ErrHardwareUnavailable, device.close())
			release()
			initialized <- err
			return
		}
		initialized <- nil
		for job := range h.jobs {
			image, err := renderDevice(job.ctx, b, device, job.scene, job.damage)
			job.reply <- hardwareResult{image, err}
		}
		err = device.close()
		release()
		h.done <- err
	}()
	stop := armWatchdog(onStall)
	defer stop()
	if err := <-initialized; err != nil {
		return nil, err
	}
	return h, nil
}
func (h *hardware) Backend() BackendObservation {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return BackendObservation{Name: "unavailable", Reason: "closed"}
	}
	return h.obs
}
func (h *hardware) Compose(ctx context.Context, s Scene, d []common.Rect) (*common.Lease, error) {
	if ctx == nil {
		return nil, ErrScene
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := armWatchdog(h.onStall)
	defer stop()
	reply := make(chan hardwareResult, 1)
	h.jobs <- hardwareJob{ctx, s, d, reply}
	// Do not return or free any scene leases while the FFI owner is using them.
	// A hung native driver requires owned compositor process recovery; a Go
	// context cannot safely interrupt an in-flight native GL call.
	r := <-reply
	if errors.Is(r.err, context.DeadlineExceeded) && parent.Err() == nil {
		return nil, ErrHardwareLost
	}
	return r.image, r.err
}
func (h *hardware) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return h.closeErr
	}
	h.closed = true
	stop := armWatchdog(h.onStall)
	defer stop()
	close(h.jobs)
	h.closeErr = <-h.done
	return h.closeErr
}

func renderDevice(ctx context.Context, b *common.Budget, device graphicsDevice, s Scene, d []common.Rect) (*common.Lease, error) {
	w, h, layers, _, meta, err := prepareScene(s, d)
	if err != nil {
		return nil, err
	}
	defer releaseLayers(layers)
	return common.ReadSnapshot(b, meta, &deviceReader{ctx: ctx, budget: b, device: device, w: w, h: h, layers: layers})
}

type deviceReader struct {
	ctx    context.Context
	budget *common.Budget
	device graphicsDevice
	w, h   uint32
	layers []prepared
	done   bool
}

func (r *deviceReader) Read(out []byte) (int, error) {
	if r.done || uint64(len(out)) != uint64(r.w)*uint64(r.h)*4 {
		return 0, ErrScene
	}
	r.done = true
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if err := r.device.compose(r.ctx, r.budget, r.w, r.h, r.layers, out); err != nil {
		return 0, err
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return len(out), nil
}

func fillAxisMap(out []int32, clip0, clip1, d0, d1, s0, s1 int64, fixed bool) {
	for x := clip0; x < clip1; x++ {
		v := sample(x, d0, d1, s0, s1)
		if fixed {
			v /= 256
		}
		out[x] = int32(v)
	}
}

// In the native NWC executable, onStall terminates that owned component;
// the existing supervisor observes actual exit and cleans its application.
// A Go context by itself cannot cancel an in-flight EGL/GL driver call.
func armWatchdog(onStall func()) func() {
	if onStall == nil {
		return func() {}
	}
	timer := time.AfterFunc(5*time.Second, onStall)
	return func() { timer.Stop() }
}

// NewDeviceFallback attempts the renderer only after an exact descriptor
// was handed over by the trusted control channel. Failed initialization
// leaves software available, unless native cleanup itself is unproven.
func NewDeviceFallback(b *common.Budget, file *os.File, proof RenderNodeIdentity, onStall func()) (*Fallback, error) {
	preferred, e := NewHardware(b, file, proof, onStall)
	if e == nil {
		return NewFallback(b, preferred)
	}
	if errors.Is(e, ErrHardwareLost) {
		return nil, e
	}
	f, err := NewFallback(b, nil)
	if err != nil {
		return nil, err
	}
	f.reason = "hardware-initialization-failed"
	if errors.Is(e, ErrDevice) {
		f.reason = "hardware-device-denied"
	}
	return f, nil
}
