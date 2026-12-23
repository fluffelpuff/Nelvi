package nwc

import (
	"encoding/binary"
	"errors"
	"testing"
)

func words(w ...uint32) []byte {
	b := make([]byte, 4*len(w))
	for i, v := range w {
		binary.NativeEndian.PutUint32(b[i*4:], v)
	}
	return b
}
func strarg(s string) []byte {
	n := len(s) + 1
	b := words(uint32(n))
	p := make([]byte, (n+3)&^3)
	copy(p, s)
	return append(b, p...)
}

// Deliberately small synthetic binding catalog. It is not an upstream XML
// substitute, cannot be advertised, and is used only to exercise the parser.
func fixtureCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, e := NewCatalog([]InterfaceSpec{
		{Name: "wl_display", Version: 1, Requests: []MessageSpec{{Name: "get_registry", Since: 1, Args: []Argument{{Kind: NewIDArg, Interface: "wl_registry"}}}}, Events: []MessageSpec{{Name: "error", Since: 1}, {Name: "delete_id", Since: 1, Args: []Argument{{Kind: UintArg}}}}},
		{Name: "wl_registry", Version: 1, Requests: []MessageSpec{{Name: "bind", Since: 1, Args: []Argument{{Kind: UintArg}, {Kind: NewIDArg}}}}},
		{Name: "fixture_pool", Version: 2, Requests: []MessageSpec{{Name: "create", Since: 1, Args: []Argument{{Kind: FDArg}, {Kind: IntArg}, {Kind: NewIDArg, Interface: "fixture_buffer"}}}, {Name: "advanced", Since: 2}, {Name: "destroy", Since: 1, Destructor: true}}},
		{Name: "fixture_buffer", Version: 1, Requests: []MessageSpec{{Name: "destroy", Since: 1, Destructor: true}, {Name: "related", Since: 1, Args: []Argument{{Kind: ObjectArg, Interface: "fixture_buffer", Nullable: true}}}}},
	})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func bindarg(name string, version, id uint32) []byte {
	b := append(words(1), strarg(name)...)
	return append(b, words(version, id)...)
}
func TestObjectVersionAndConstructors(t *testing.T) {
	c := fixtureCatalog(t)
	table, e := NewObjectTable(c)
	if e != nil {
		t.Fatal(e)
	}
	valid := func(m Message) ValidatedRequest {
		t.Helper()
		r, e := table.Validate(m)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	r := valid(Message{Object: 1, Body: words(2)})
	if e = table.InstallConstructors(r); e != nil {
		t.Fatal(e)
	}
	if _, e = table.Validate(Message{Object: 1, Body: words(2)}); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	r = valid(Message{Object: 2, Body: bindarg("fixture_pool", 1, 3)})
	if e = table.InstallConstructors(r); e != nil {
		t.Fatal(e)
	}
	if _, e = table.Validate(Message{Object: 3, Opcode: 1}); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	if _, e = table.Validate(Message{Object: 2, Body: bindarg("fixture_pool", 3, 4)}); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	if _, e = table.Validate(Message{Object: 2, Body: bindarg("fixture_pool", 1, serverIDStart)}); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	r = valid(Message{Object: 3, Body: words(16, 4)})
	if r.FDCount != 1 || r.Constructors[0].Version != 1 {
		t.Fatal(r)
	}
	if e = table.InstallConstructors(r); e != nil {
		t.Fatal(e)
	}
	if _, e = table.Validate(Message{Object: 4, Opcode: 1, Body: words(3)}); !errors.Is(e, ErrProtocol) {
		t.Fatal(e)
	}
	valid(Message{Object: 4, Opcode: 1, Body: words(0)})
	if e = table.RetireClientID(4); e != nil {
		t.Fatal(e)
	}
	valid(Message{Object: 3, Body: words(16, 4)})
	other, _ := NewObjectTable(c)
	if _, ok := other.Object(3); ok {
		t.Fatal("cross-client object")
	}
}
func TestArgumentsRejectMalformed(t *testing.T) {
	cases := []struct {
		b []byte
		a []Argument
	}{
		{words(0), []Argument{{Kind: StringArg}}},
		{append(words(2), []byte{0xff, 0, 0, 0}...), []Argument{{Kind: StringArg}}},
		{append(words(3), []byte{'a', 0, 0, 0}...), []Argument{{Kind: StringArg}}},
		{words(0xffffffff), []Argument{{Kind: ArrayArg}}},
		{words(1, 2), []Argument{{Kind: UintArg}}},
		{words(0), []Argument{{Kind: NewIDArg, Interface: "a"}}},
		{append(strarg("fixture_pool"), words(0, 5)...), []Argument{{Kind: NewIDArg}}},
	}
	for i, c := range cases {
		if _, _, e := DecodeArguments(c.b, c.a); !errors.Is(e, ErrArguments) {
			t.Fatalf("case %d: %v", i, e)
		}
	}
	if v, n, e := DecodeArguments(append(strarg("abc"), words(7)...), []Argument{{Kind: StringArg}, {Kind: FDArg}, {Kind: UintArg}}); e != nil || n != 1 || string(v[0].Bytes) != "abc" || v[2].Word != 7 {
		t.Fatal(v, n, e)
	}
}
