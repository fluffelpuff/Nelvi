//go:build !linux

package server

import (
	"errors"
	"net"
	"net/http"
)

const HostDeploymentSocket = "/tmp/nelvi-host-maintenance/control.sock"

func (s *Server) StartHostDeploymentSocket() (*http.Server, net.Listener, func(), error) {
	return nil, nil, nil, errors.New("host deployment requires Linux Core container")
}
