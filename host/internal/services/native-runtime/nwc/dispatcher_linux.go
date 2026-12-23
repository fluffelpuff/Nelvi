//go:build linux

package nwc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/nga"
)

// Request owns the received descriptors until the handler explicitly takes
// one. DispatchOne closes every unclaimed descriptor, including on error.
// The handler assumes ownership of each taken descriptor immediately.
type Request struct {
	ValidatedRequest
	files []*os.File
}

func (r *Request) TakeFD(index int) (*os.File, error) {
	if index < 0 || index >= len(r.files) || r.files[index] == nil {
		return nil, ErrProtocol
	}
	f := r.files[index]
	r.files[index] = nil
	return f, nil
}
func (r *Request) close() {
	for _, f := range r.files {
		if f != nil {
			_ = f.Close()
		}
	}
	r.files = nil
}

type Dispatcher struct {
	wire               *Wire
	objects            *ObjectTable
	managedDiagnostics bool
}

func NewDispatcher(w *Wire, c *Catalog) (*Dispatcher, error) {
	if w == nil {
		return nil, ErrProtocol
	}
	o, err := NewObjectTable(c)
	if err != nil {
		return nil, err
	}
	return &Dispatcher{wire: w, objects: o}, nil
}
func (d *Dispatcher) Close() error { return d.wire.Close() }

// DispatchOne is the actual validated receive/dispatch boundary. The handler
// must reject any request whose resource/role semantics are not implemented;
// it may not expose an interface until all advertised methods are supported.
// Constructor installation happens only after successful handling. Handlers
// retain their resource objects separately, and must clean them on disconnect.

func (d *Dispatcher) DispatchOne(handler func(*Request) error) error {
	return d.dispatchOne(handler, nil, false, nil)
}

// post runs only after constructors are installed, allowing events on new IDs.
func (d *Dispatcher) dispatchOne(handler, post func(*Request) error, report bool, lock func() func()) (err error) {
	defer func() {
		if err != nil {
			_ = d.wire.Close()
		}
	}()
	if handler == nil {
		return ErrProtocol
	}
	msg, e := d.wire.Read()
	if e != nil {
		return e
	}
	unlock := func() {}
	if lock != nil {
		unlock = lock()
	}
	request, e := d.objects.Validate(msg)
	if d.managedDiagnostics {
		iface := "unknown"
		if obj, ok := d.objects.Object(msg.Object); ok {
			iface = obj.Interface
		}
		defer func() {
			if err != nil {
				fmt.Fprintf(os.Stderr, "NWC_PROTOCOL_ERROR interface=%s opcode=%d reason=%s\n", iface, msg.Opcode, protocolDiagnosticReason(err))
			}
		}()
	}
	if e != nil {
		if report {
			code := uint32(0)
			if _, ok := d.objects.Object(msg.Object); ok {
				code = 1
			}
			_ = d.protocolError(msg.Object, code, "invalid object or request")
		}
		unlock()
		return e
	}
	unlock()
	files, e := d.wire.TakeFDs(request.FDCount)
	if e != nil {
		return e
	}
	r := &Request{ValidatedRequest: request, files: files}
	defer r.close()
	if lock != nil {
		unlock = lock()
		defer unlock()
		verified, err := d.objects.Validate(msg)
		if err != nil || verified.FDCount != request.FDCount {
			return ErrProtocol
		}
		r.ValidatedRequest = verified
		request = verified
	}
	if e = handler(r); e != nil {
		if report {
			code := uint32(3)
			object := msg.Object
			if pe, ok := e.(requestError); ok {
				code = pe.code
			} else if pe, ok := e.(objectRequestError); ok {
				object, code = pe.object, pe.code
			}
			_ = d.protocolError(object, code, "request rejected")
		}
		return e
	}
	if e = d.objects.InstallConstructors(request); e != nil {
		return e
	}
	if post != nil {
		if e = post(r); e != nil {
			return e
		}
	}
	if request.Destructor {
		if request.Object.ID >= serverIDStart {
			delete(d.objects.live, request.Object.ID)
			return nil
		}
		return d.DeleteClientObject(request.Object.ID)
	}
	return nil
}

func protocolDiagnosticReason(err error) string {
	var viewport viewportCommitError
	switch {
	case errors.Is(err, common.ErrBudget):
		return "allocation-budget"
	case errors.Is(err, errPresentationLimit):
		return "presentation-envelope"
	case errors.Is(err, common.ErrGeometry):
		return "geometry"
	case errors.Is(err, nga.ErrScene):
		return "scene"
	case errors.Is(err, ErrSurface):
		return "surface-state"
	case errors.Is(err, ErrSHM):
		return "shared-memory"
	case errors.As(err, &viewport):
		return "viewport"
	case errors.Is(err, ErrProtocol):
		return "protocol"
	default:
		return "request-or-transport"
	}
}

// DeleteClientObject sends the generated display delete_id event and retires
// the ID only after successful transmission. Used for destructor requests
// and completed client-allocated callback objects.
func (d *Dispatcher) DeleteClientObject(id uint32) error {
	if id < 2 || id >= serverIDStart {
		return ErrProtocol
	}
	if _, ok := d.objects.Object(id); !ok {
		return ErrProtocol
	}
	display := d.objects.catalog.interfaces["wl_display"]
	for i, event := range display.Events {
		if event.Name == "delete_id" {
			if event.Since != 1 || len(event.Args) != 1 || event.Args[0].Kind != UintArg {
				return ErrProtocol
			}
			var b [4]byte
			binary.NativeEndian.PutUint32(b[:], id)
			if e := d.wire.Send(Message{Object: 1, Opcode: uint16(i), Body: b[:]}, nil); e != nil {
				return e
			}
			return d.objects.RetireClientID(id)
		}
	}
	return ErrProtocol
}
