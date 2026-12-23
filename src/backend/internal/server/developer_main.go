//go:build !nelvi_dev

package server

import "nelvi/internal/store"

func developerMethods() []coreMethodDefinition { return nil }
func (s *Server) dispatchDeveloper(_ *requestContext, _ store.PublicUser) (dispatchResult, bool) {
	return dispatchResult{}, false
}
