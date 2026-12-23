//go:build !linux

package networkgateway

import (
	"errors"
	"net"
	"os"
)

func nativeHostSocketOwner(os.FileInfo) (uint32, uint32, error) {
	return 0, 0, errors.New("native host transport requires Linux")
}
func verifyNativeHostPeer(net.Conn, uint32, uint32) error {
	return errors.New("native host transport requires Linux")
}
