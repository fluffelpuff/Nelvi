package ngs

import (
	"io"
	"nelvi.host/internal/services/native-runtime/common"
)

// readStartGate consumes precisely one private start record on the inherited,
// manager-authorized attachment. It is not a browser message or input grant.
// A new attachment requires a new epoch and a fresh selection. WS framing is the
// only private-stream mode; the admitted Core adapter terminates RTC.
func readStartGate(r io.Reader, epoch uint64) error {
	h, err := common.ReadHeader(r, common.NGS, 10)
	if err != nil {
		return err
	}
	if h.Type != common.NGSPrivateStart || h.Epoch != epoch || h.Sequence != 1 || h.Length != 10 {
		return ErrProtocol
	}
	var p [10]byte
	if _, err = io.ReadFull(r, p[:]); err != nil {
		return err
	}
	if le.Uint64(p[:]) == 0 || p[8] != 0 || p[9] != 0 {
		return ErrProtocol
	}
	return nil
}
