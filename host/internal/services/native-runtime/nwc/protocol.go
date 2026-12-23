package nwc

import (
	"errors"
	"fmt"

	"nelvi.host/internal/services/native-runtime/common"
)

var ErrProtocol = errors.New("native graphics: invalid Wayland protocol object or request")

const serverIDStart uint32 = 0xff000000

// InterfaceSpec and MessageSpec are the generated, immutable XML binding
// descriptors. Request and event slice order is the upstream wire opcode.
type InterfaceSpec struct {
	Name             string
	Version          uint32
	Requests, Events []MessageSpec
}
type MessageSpec struct {
	Name       string
	Since      uint32
	Destructor bool
	Args       []Argument
}
type Message struct {
	Object uint32
	Opcode uint16
	Body   []byte
}
type Catalog struct{ interfaces map[string]*InterfaceSpec }

func NewCatalog(specs []InterfaceSpec) (*Catalog, error) {
	c := &Catalog{interfaces: make(map[string]*InterfaceSpec, len(specs))}
	for _, s := range specs {
		if s.Name == "" || s.Version == 0 || c.interfaces[s.Name] != nil || len(s.Requests) > 65536 || len(s.Events) > 65536 {
			return nil, ErrProtocol
		}
		copySpec := s
		for _, pair := range []struct {
			src  []MessageSpec
			dest *[]MessageSpec
		}{{s.Requests, &copySpec.Requests}, {s.Events, &copySpec.Events}} {
			*pair.dest = make([]MessageSpec, len(pair.src))
			names := map[string]bool{}
			for i, m := range pair.src {
				if m.Name == "" || m.Since == 0 || m.Since > s.Version || names[m.Name] {
					return nil, ErrProtocol
				}
				names[m.Name] = true
				m.Args = append([]Argument(nil), m.Args...)
				for _, a := range m.Args {
					switch a.Kind {
					case IntArg, UintArg, FixedArg, StringArg, ObjectArg, NewIDArg, ArrayArg, FDArg:
					default:
						return nil, ErrProtocol
					}
					if a.Nullable && a.Kind != StringArg && a.Kind != ObjectArg && a.Kind != ArrayArg {
						return nil, ErrProtocol
					}
					if a.Interface != "" && a.Kind != ObjectArg && a.Kind != NewIDArg {
						return nil, ErrProtocol
					}
				}
				(*pair.dest)[i] = m
			}
		}
		c.interfaces[s.Name] = &copySpec
	}
	for _, s := range c.interfaces {
		for _, messages := range [][]MessageSpec{s.Requests, s.Events} {
			for _, m := range messages {
				for _, a := range m.Args {
					if a.Interface != "" && c.interfaces[a.Interface] == nil {
						return nil, fmt.Errorf("%w: missing interface %s", ErrProtocol, a.Interface)
					}
				}
			}
		}
	}
	return c, nil
}

// ObjectTable is per Wayland client, owned by its serialized request loop.
// IDs are client allocated except for server-owned data offers. The disjoint
// server allocator cannot collide with client constructors. This table never treats
// an untrusted Wayland object ID as a Workspace window/session credential.
type ObjectTable struct {
	catalog      *Catalog
	live         map[uint32]Object
	nextServerID uint32
}
type Object struct {
	ID, Version uint32
	Interface   string
}
type Constructor struct {
	ID, Version uint32
	Interface   string
}

type ValidatedRequest struct {
	Object       Object
	Method       string
	Destructor   bool
	Values       []Value
	Constructors []Constructor
	FDCount      int
}

func NewObjectTable(c *Catalog) (*ObjectTable, error) {
	if c == nil || c.interfaces["wl_display"] == nil {
		return nil, ErrProtocol
	}
	return &ObjectTable{catalog: c, live: map[uint32]Object{1: {ID: 1, Version: 1, Interface: "wl_display"}}}, nil
}
func (t *ObjectTable) Object(id uint32) (Object, bool) { o, ok := t.live[id]; return o, ok }
func (t *ObjectTable) Validate(m Message) (ValidatedRequest, error) {
	obj, ok := t.live[m.Object]
	if !ok {
		return ValidatedRequest{}, ErrProtocol
	}
	iface := t.catalog.interfaces[obj.Interface]
	if iface == nil || int(m.Opcode) >= len(iface.Requests) {
		return ValidatedRequest{}, ErrProtocol
	}
	spec := iface.Requests[m.Opcode]
	if spec.Since > obj.Version {
		return ValidatedRequest{}, ErrProtocol
	}
	values, n, err := DecodeArguments(m.Body, spec.Args)
	if err != nil {
		return ValidatedRequest{}, err
	}
	out := ValidatedRequest{Object: obj, Method: spec.Name, Destructor: spec.Destructor, Values: values, FDCount: n}
	pos := 0
	newIDs := map[uint32]bool{}
	for _, a := range spec.Args {
		v := values[pos]
		pos++
		switch a.Kind {
		case ObjectArg:
			if v.Null {
				continue
			}
			other, exists := t.live[v.Word]
			if !exists || (a.Interface != "" && other.Interface != a.Interface) {
				return ValidatedRequest{}, ErrProtocol
			}
		case NewIDArg:
			target, version, id := a.Interface, obj.Version, v.Word
			if target == "" {
				target, version, id = string(v.Bytes), v.Word, values[pos].Word
				pos++
			}
			desc := t.catalog.interfaces[target]
			if desc == nil {
				return ValidatedRequest{}, ErrProtocol
			}
			if a.Interface != "" {
				version = min(version, desc.Version)
			} // child inherits bound parent version
			if id < 2 || id >= serverIDStart || version == 0 || version > desc.Version || newIDs[id] {
				return ValidatedRequest{}, ErrProtocol
			}
			if _, exists := t.live[id]; exists {
				return ValidatedRequest{}, ErrProtocol
			}
			newIDs[id] = true
			out.Constructors = append(out.Constructors, Constructor{ID: id, Version: version, Interface: target})
		}
	}
	if len(t.live)+len(out.Constructors) > common.MaxObjectsPerClient {
		return ValidatedRequest{}, ErrProtocol
	}
	return out, nil
}

// InstallConstructors runs after successful handling/admission. For dynamic
// registry binds the handler MUST check the actually advertised global and
// negotiated version; a known XML interface is not authorization to bind it.
func (t *ObjectTable) InstallConstructors(r ValidatedRequest) error {
	if len(t.live)+len(r.Constructors) > common.MaxObjectsPerClient {
		return ErrProtocol
	}
	seen := map[uint32]bool{}
	for _, c := range r.Constructors {
		spec := t.catalog.interfaces[c.Interface]
		if spec == nil || c.ID < 2 || c.ID >= serverIDStart || c.Version == 0 || c.Version > spec.Version || seen[c.ID] {
			return ErrProtocol
		}
		if _, ok := t.live[c.ID]; ok {
			return ErrProtocol
		}
		seen[c.ID] = true
	}
	for _, c := range r.Constructors {
		t.live[c.ID] = Object{ID: c.ID, Version: c.Version, Interface: c.Interface}
	}
	return nil
}

// RetireClientID is called only after the actual wl_display.delete_id event
// has been successfully written by the dispatcher. The client cannot reuse
// an ID that is still live or awaiting acknowledgement.
func (t *ObjectTable) RetireClientID(id uint32) error {
	if id < 2 || id >= serverIDStart {
		return ErrProtocol
	}
	if _, ok := t.live[id]; !ok {
		return ErrProtocol
	}
	delete(t.live, id)
	return nil
}

// Server-created offer IDs live in the disjoint Wayland server ID range.
// Never recycle them within a connection; destruction has no delete_id event.
func (t *ObjectTable) allocateServerObject(iface string, version uint32) (uint32, error) {
	spec := t.catalog.interfaces[iface]
	if spec == nil || version == 0 || len(t.live) >= common.MaxObjectsPerClient {
		return 0, ErrProtocol
	}
	if t.nextServerID == 0 {
		t.nextServerID = serverIDStart
	}
	if t.nextServerID == ^uint32(0) {
		return 0, ErrProtocol
	}
	id := t.nextServerID
	t.nextServerID++
	t.live[id] = Object{ID: id, Version: min(version, spec.Version), Interface: iface}
	return id, nil
}
