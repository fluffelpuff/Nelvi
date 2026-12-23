package ngs

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"nelvi.host/internal/services/native-runtime/common"
)

func TestNGWProducerVectors(t *testing.T) {
	dir := os.Getenv("NELVI_NGW_VECTORS")
	if dir == "" {
		t.Skip("cross-language fixture directory not requested")
	}
	b := common.NewBudget(common.GraphicsBudget)
	const w, h = 130, 129
	old := make([]byte, w*h*4)
	for i := 0; i < len(old); i += 4 {
		old[i] = 17
		old[i+1] = 34
		old[i+2] = 51
		old[i+3] = 255
	}
	// Asymmetric opaque corners detect both vertical/horizontal inversions
	// already in the first actual draw, independently of the damage packet.
	copy(old[:4], []byte{240, 16, 32, 255})
	copy(old[(w-1)*4:w*4], []byte{32, 240, 16, 255})
	copy(old[(h-1)*w*4:((h-1)*w+1)*4], []byte{16, 32, 240, 255})
	copy(old[len(old)-4:], []byte{200, 150, 100, 255})
	if e := os.WriteFile(filepath.Join(dir, "initial.bin"), old, 0600); e != nil {
		t.Fatal(e)
	}
	next := bytes.Clone(old)
	next[(64*w+65)*4] = 123
	next[(65*w+66)*4+1] = 222
	a := image(t, b, w, h, 1, old)
	defer a.Release()
	z := image(t, b, w, h, 2, next)
	defer z.Release()
	m, e := a.Metadata()
	if e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	writer := NewWriter(&out, 7)
	save := func(name string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, name), out.Bytes(), 0600); e != nil {
			t.Fatal(e)
		}
		out.Reset()
	}
	if e = writer.Message(common.MessageWelcome, Welcome(RGBA|Touch)); e != nil {
		t.Fatal(e)
	}
	save("welcome.bin")
	snap, e := EncodeSnapshot([]Window{{ID: 1, Geometry: m.Geometry, State: 17, Title: "Fixture", AppID: "nelvi.fixture"}})
	if e != nil {
		t.Fatal(e)
	}
	if e = writer.Message(Snapshot, snap); e != nil {
		t.Fatal(e)
	}
	save("snapshot.bin")
	p, e := PlanFrame(b, a, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = writer.Frame(b, a, p); e != nil {
		t.Fatal(e)
	}
	save("full.bin")
	if e = writer.Message(StateReady, nil); e != nil {
		t.Fatal(e)
	}
	save("ready.bin")
	p, e = PlanFrame(b, z, a, false)
	if e != nil {
		t.Fatal(e)
	}
	if p.Base != 1 {
		t.Fatal("expected actual delta")
	}
	if e = writer.Frame(b, z, p); e != nil {
		t.Fatal(e)
	}
	save("damage.bin")
	if e = os.WriteFile(filepath.Join(dir, "expected.bin"), next, 0600); e != nil {
		t.Fatal(e)
	}
}

func TestNGWCompressedVectors(t *testing.T) {
	dir := os.Getenv("NELVI_NGW_VECTORS")
	b := common.NewBudget(common.GraphicsBudget)
	const w, h = 130, 129
	first := bytes.Repeat([]byte{17, 34, 51, 255}, w*h)
	next := bytes.Clone(first)
	next[(64*w+65)*4] = 123
	a := image(t, b, w, h, 1, first)
	defer a.Release()
	z := image(t, b, w, h, 2, next)
	defer z.Release()
	var out bytes.Buffer
	writer := NewWriter(&out, 7)
	save := func(name string) {
		t.Helper()
		if dir != "" {
			if e := os.WriteFile(filepath.Join(dir, name+".bin"), out.Bytes(), 0600); e != nil {
				t.Fatal(e)
			}
		}
		out.Reset()
	}
	if e := writer.Message(common.MessageWelcome, Welcome(RGBA|Touch|Zlib|Viewport)); e != nil {
		t.Fatal(e)
	}
	save("compressed-welcome")
	m, _ := a.Metadata()
	snap, _ := EncodeSnapshot([]Window{{ID: 1, Geometry: m.Geometry, State: 17}})
	if e := writer.Message(Snapshot, snap); e != nil {
		t.Fatal(e)
	}
	save("compressed-snapshot")
	p, e := PlanFrame(b, a, nil, false)
	if e != nil {
		t.Fatal(e)
	}
	p.Compress = true
	if e = writer.Frame(b, a, p); e != nil {
		t.Fatal(e)
	}
	if out.Bytes()[64] != 3 || out.Len() >= len(first)/4 {
		t.Fatal("full not compressed", out.Len())
	}
	save("compressed-full")
	if e = writer.Message(StateReady, nil); e != nil {
		t.Fatal(e)
	}
	save("compressed-ready")
	p, e = PlanFrame(b, z, a, false)
	if e != nil || p.Base != 1 {
		t.Fatal(p, e)
	}
	p.Compress = true
	if e = writer.Frame(b, z, p); e != nil {
		t.Fatal(e)
	}
	if out.Bytes()[82] != 3 {
		t.Fatal("damage not compressed")
	}
	save("compressed-damage")
	if b.Used() != uint64(len(first)*2) {
		t.Fatal("compression budget leaked", b.Used())
	}
	if dir != "" {
		if e = os.WriteFile(filepath.Join(dir, "compressed-expected.bin"), next, 0600); e != nil {
			t.Fatal(e)
		}
	}
}
