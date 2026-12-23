//go:build linux

package nwc

import (
	"context"
	"net"
	"sync"
	"syscall"

	"nelvi.host/internal/services/native-runtime/common"
	"nelvi.host/internal/services/native-runtime/ngs"
)

// ServeCoreListener owns a caller-created private Unix listener and all its
// accepted clients. It never binds a pathname or exposes TCP. The future
// verified NWC bootstrap supplies the listener and mapped application UID/GID;
// this function is not yet invoked by the active Sway/WayVNC startup path.
// Local Wayland peer identity is not a Workspace or manager authorization.
func ServeCoreListener(ctx context.Context, listener *net.UnixListener, catalog *Catalog, uid, gid uint32) error {
	return ServeCoreListenerWithLayout(ctx, listener, catalog, uid, gid, "us")
}

// layout is trusted bootstrap configuration, not a guest or browser override.
func ServeCoreListenerWithLayout(ctx context.Context, listener *net.UnixListener, catalog *Catalog, uid, gid uint32, layout string) error {
	return serveCoreListener(ctx, listener, catalog, uid, gid, layout, nil, nil)
}

func serveCoreListener(ctx context.Context, listener *net.UnixListener, catalog *Catalog, uid, gid uint32, layout string, attachments <-chan NGSAttachment, managed *managedNWC) error {
	if listener == nil {
		return ErrProtocol
	}
	defer listener.Close()
	if ctx == nil || listener.Addr() == nil || listener.Addr().Network() != "unix" {
		return ErrProtocol
	}
	if err := checkCoreProfile(catalog); err != nil {
		return err
	}
	session, err := newSurfaceSessionWithLayout(layout)
	if err != nil {
		return err
	}
	session.ctx = ctx
	defer session.close()
	if managed != nil {
		session.managedProfile = true
		if session.keyboard == nil {
			return ErrInput
		}
		if err := managed.start(ctx, graphicsSource{session}); err != nil {
			return err
		}
		defer managed.close()
		attachments = managed.attachments
	}
	if attachments != nil {
		attachCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-attachCtx.Done():
					return
				case a, ok := <-attachments:
					if !ok {
						return
					}
					if a.Conn == nil {
						continue
					}
					if a.Epoch == 0 {
						_ = a.Conn.Close()
						continue
					}
					_ = ngs.Serve(attachCtx, a.Conn, a.Epoch, graphicsSource{session}, session.pipeline.budget)
				}
			}
		}()
		defer func() { cancel(); <-done }()
	}
	var mu sync.Mutex
	var clients sync.WaitGroup
	active := map[*net.UnixConn]struct{}{}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer func() {
		stop()
		mu.Lock()
		for c := range active {
			_ = c.Close()
		}
		mu.Unlock()
		clients.Wait()
	}()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if !sameLocalPeer(conn, uid, gid) {
			_ = conn.Close()
			continue
		}
		mu.Lock()
		if ctx.Err() != nil || len(active) >= common.MaxWaylandClients {
			mu.Unlock()
			_ = conn.Close()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		active[conn] = struct{}{}
		clients.Add(1)
		mu.Unlock()
		go func(c *net.UnixConn) {
			defer clients.Done()
			client, e := newCoreClient(c, catalog, session)
			if e == nil {
				for client.DispatchOne() == nil {
				}
				_ = client.Close()
			}
			_ = c.Close()
			mu.Lock()
			delete(active, c)
			mu.Unlock()
		}(conn)
	}
}

func sameLocalPeer(conn *net.UnixConn, uid, gid uint32) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	var cred *syscall.Ucred
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return err == nil && sockErr == nil && cred != nil && cred.Pid > 0 && cred.Uid == uid && cred.Gid == gid
}
