package ngs

import (
	"bytes"
	"nelvi.host/internal/services/native-runtime/common"
	"testing"
)

type fakeMotionEncoder struct{ closed bool }

func (f *fakeMotionEncoder) Encode([]byte, uint32, uint32) ([]byte, bool, error) {
	return []byte{0, 0, 0, 0x9d, 1, 0x2a, 64, 0, 64, 0}, true, nil
}
func (f *fakeMotionEncoder) Close() { f.closed = true }
func TestMotionContract(t *testing.T) {
	if w, h := motionSize(3840, 2160); w != 1280 || h != 720 {
		t.Fatal(w, h)
	}
	caps, e := Hello(le.AppendUint32([]byte{1, 0, 1, 0}, RGBA|Motion))
	if e != nil || (caps&Motion != 0) != motionAvailable {
		t.Fatal(caps, e)
	}
	b := common.NewBudget(common.GraphicsBudget)
	raw := bytes.Repeat([]byte{1, 2, 3, 255}, 64*64)
	l := image(t, b, 64, 64, 1, raw)
	defer l.Release()
	p, e := PlanFrame(b, l, nil, true)
	if e != nil {
		t.Fatal(e)
	}
	p.WireID = 1
	release, e := b.ReserveExternal(motionStorage)
	if e != nil {
		t.Fatal(e)
	}
	enc := &fakeMotionEncoder{}
	m := motionLane{enc: enc, release: release, id: 1, rev: 1, width: 64, height: 64}
	var out bytes.Buffer
	sent, e := m.send(NewWriter(&out, 9), b, l, p)
	if e != nil || !sent {
		t.Fatal(sent, e)
	}
	hdr, payload, e := common.ParseMessage(out.Bytes(), common.NGS, common.MaxNGSPayload+32)
	if e != nil || hdr.Type != FrameFull || payload[32] != 4 || payload[37] != 1 || le.Uint16(payload[38:]) != 64 {
		t.Fatal(hdr, e)
	}
	m.close()
	m.close()
	if !enc.closed || b.Used() != 64*64*4 {
		t.Fatal("codec storage leak", b.Used())
	}
}

func TestMotionDisabledAtStartupKeepsLosslessCapabilities(t *testing.T) {
	old := motionDisabledAtStartup.Load()
	t.Cleanup(func() { motionDisabledAtStartup.Store(old) })
	DisableMotion()
	caps, err := Hello(le.AppendUint32([]byte{1, 0, 1, 0}, RGBA|Zlib|Motion))
	if err != nil || caps != RGBA|Zlib {
		t.Fatal(caps, err)
	}
}

type failedMotionEncoder struct{ closed bool }

func (f *failedMotionEncoder) Encode([]byte, uint32, uint32) ([]byte, bool, error) {
	return nil, false, errMotion
}
func (f *failedMotionEncoder) Close() { f.closed = true }
func TestMotionEncoderFailureLeavesLosslessFrameWritable(t *testing.T) {
	b := common.NewBudget(common.GraphicsBudget)
	raw := bytes.Repeat([]byte{1, 2, 3, 255}, 64*64)
	l := image(t, b, 64, 64, 1, raw)
	defer l.Release()
	p, err := PlanFrame(b, l, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	p.WireID = 1
	release, err := b.ReserveExternal(motionStorage)
	if err != nil {
		t.Fatal(err)
	}
	enc := &failedMotionEncoder{}
	m := motionLane{enc: enc, release: release, id: p.Meta.WindowID, rev: p.Meta.Geometry.Revision, width: 64, height: 64}
	var out bytes.Buffer
	w := NewWriter(&out, 9)
	sent, err := m.send(w, b, l, p)
	if sent || err != nil || out.Len() != 0 || !enc.closed || b.Used() != 64*64*4 {
		t.Fatal(sent, err, b.Used())
	}
	if err = w.Frame(b, l, p); err != nil {
		t.Fatal(err)
	}
	hdr, payload, err := common.ParseMessage(out.Bytes(), common.NGS, common.MaxNGSPayload+32)
	if err != nil || hdr.Type != FrameFull || payload[32] != 1 {
		t.Fatal(hdr, err)
	}
}
