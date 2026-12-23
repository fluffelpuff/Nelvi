package server

import (
	"nelvi/internal/authz"

	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"nelvi/internal/protocol"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/store"
)

// Terminal sessions are process-bound Core resources, never Docker credentials
// passed to NAPP. Each session has one immutable authenticated owner and
// one window identity, with bounded reconnect and output history.
type terminalSession struct {
	id             string
	userID         string
	orgID          string
	authSessionID  string
	workspaceHost  string
	adminWorkspace bool
	browserLocale  string
	appInstanceID  string
	windowID       string
	owner          *client
	detachTimer    *time.Timer
	output         []byte
	pending        map[string]chan servicecontroller.TerminalFrame
	mu             sync.Mutex
}

const terminalOutputHistory = 65536

func (s *Server) terminalController() (*servicecontroller.Client, error) {
	if s.cfg.ServiceControllerURL == "" || s.cfg.ServiceControllerToken == "" {
		return nil, errors.New("terminal controller is not configured")
	}
	return servicecontroller.NewClient(s.cfg.ServiceControllerURL, s.cfg.ServiceControllerToken, nil)
}
func (s *Server) terminalSession(id string) (*terminalSession, bool) {
	s.terminalsMu.Lock()
	defer s.terminalsMu.Unlock()
	item, ok := s.terminals[id]
	return item, ok
}
func (s *Server) terminalReleaseConnection(c *client) {
	s.terminalsMu.Lock()
	items := make([]*terminalSession, 0)
	for _, session := range s.terminals {
		items = append(items, session)
	}
	s.terminalsMu.Unlock()
	for _, session := range items {
		session.mu.Lock()
		if session.owner == c {
			session.owner = nil
			if session.detachTimer != nil {
				session.detachTimer.Stop()
			}
			id := session.id
			session.detachTimer = time.AfterFunc(40*time.Second, func() {
				current, ok := s.terminalSession(id)
				if !ok {
					return
				}
				current.mu.Lock()
				detached := current.owner == nil
				current.mu.Unlock()
				if detached {
					s.closeTerminalSession(id)
				}
			})
		}
		session.mu.Unlock()
	}
}
func (s *Server) closeTerminalSession(id string) {
	s.terminalsMu.Lock()
	session := s.terminals[id]
	if session != nil {
		delete(s.terminals, id)
	}
	s.terminalsMu.Unlock()
	if session == nil {
		return
	}
	session.mu.Lock()
	if session.detachTimer != nil {
		session.detachTimer.Stop()
	}
	for key, ch := range session.pending {
		delete(session.pending, key)
		select {
		case ch <- servicecontroller.TerminalFrame{Type: "result", Status: 1, Error: "Terminal session closed"}:
		default:
		}
	}
	session.mu.Unlock()
	controller, err := s.terminalController()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_ = controller.TerminalClose(ctx, id)
}
func (s *Server) terminalCloseUser(userID string) {
	s.terminalsMu.Lock()
	ids := make([]string, 0)
	for id, item := range s.terminals {
		if item.userID == userID {
			ids = append(ids, id)
		}
	}
	s.terminalsMu.Unlock()
	for _, id := range ids {
		s.closeTerminalSession(id)
	}
}
func (s *Server) terminalCloseAuthSession(authSessionID string) {
	s.terminalsMu.Lock()
	ids := make([]string, 0)
	for id, item := range s.terminals {
		if item.authSessionID == authSessionID {
			ids = append(ids, id)
		}
	}
	s.terminalsMu.Unlock()
	for _, id := range ids {
		s.closeTerminalSession(id)
	}
}
func (s *Server) terminalCloseAll() {
	s.terminalsMu.Lock()
	ids := make([]string, 0, len(s.terminals))
	for id := range s.terminals {
		ids = append(ids, id)
	}
	s.terminalsMu.Unlock()
	for _, id := range ids {
		s.closeTerminalSession(id)
	}
}
func (s *Server) terminalOwned(rc *requestContext, user store.PublicUser, id string) (*terminalSession, bool) {
	session, ok := s.terminalSession(id)
	if !ok || rc.request.Context == nil {
		return nil, false
	}
	_, _, authSession, valid := rc.client.authSnapshot()
	if !valid || authSession.ID == "" || session.userID != user.ID || session.orgID != user.OrganizationID || session.authSessionID != authSession.ID || session.workspaceHost != rc.client.workspaceHost || session.adminWorkspace != rc.client.adminWorkspace || session.appInstanceID != rc.request.Context.AppInstanceID || session.windowID != rc.request.Context.WindowID {
		return nil, false
	}
	session.mu.Lock()
	if session.detachTimer != nil {
		session.detachTimer.Stop()
		session.detachTimer = nil
	}
	session.owner = rc.client
	session.mu.Unlock()
	return session, true
}
func (s *Server) terminalEmit(session *terminalSession, typ string, data any) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session.mu.Lock()
	owner := session.owner
	session.mu.Unlock()
	if owner == nil || owner.closed.Load() {
		return
	}
	ctx = adminWorkspaceContext(ctx, owner.adminWorkspace)
	user, ok, err := s.currentAuthenticatedUser(ctx, owner)
	if err != nil {
		s.observeDependency("persistence", err)
		return
	}
	if !ok {
		return
	}
	allowed, hostErr := s.workspaceHostAllows(ctx, session.workspaceHost, user.OrganizationID)
	if hostErr != nil {
		s.observeDependency("persistence", hostErr)
		return
	}
	if !allowed {
		return
	}
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		s.observeDependency("persistence", authorityErr)
		return
	}
	user = authority.User
	_, _, authSession, valid := owner.authSnapshot()
	if err != nil || !ok || !valid || authSession.ID != session.authSessionID || user.ID != session.userID || user.OrganizationID != session.orgID || !authz.DecideSnapshot(authority, "nelvi.terminal.execute").Allowed {
		return
	}
	_ = owner.conn.WriteJSON(protocol.Event{Protocol: protocol.Name, Type: "event", ID: "terminal-" + session.id, Topic: "nelvi.terminal.session", Data: map[string]any{"sessionId": session.id, "type": typ, "data": data}, Context: s.messageContext(owner, nil), Time: time.Now().UTC()})
}

// terminalConsume forwards the terminal agent's frames to the owning
// WebSocket until the PTY exits or the agent stream ends, then closes the
// session. It runs in its own goroutine, started after the open response.
func (s *Server) terminalConsume(session *terminalSession) {
	// A panic ends this terminal only; the PTY container is closed as well.
	defer func() {
		if value := recover(); value != nil {
			s.reportPanic("ws.terminal", value, map[string]any{"terminalId": session.id})
			s.closeTerminalSession(session.id)
		}
	}()
	controller, err := s.terminalController()
	if err != nil {
		s.terminalEmit(session, "error", err.Error())
		s.closeTerminalSession(session.id)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = controller.TerminalEvents(ctx, session.id, func(frame servicecontroller.TerminalFrame) error {
		switch frame.Type {
		case "output":
			decoded, err := base64.StdEncoding.DecodeString(frame.Data)
			if err != nil || len(decoded) > 8192 {
				return errors.New("invalid terminal output")
			}
			session.mu.Lock()
			session.output = append(session.output, decoded...)
			if len(session.output) > terminalOutputHistory {
				session.output = append([]byte(nil), session.output[len(session.output)-terminalOutputHistory:]...)
			}
			session.mu.Unlock()
			s.terminalEmit(session, "output", frame.Data)
		case "command":
			// The child process cannot issue Core requests on its own. Every command
			// is reauthorized using the active session and canonical domain services.
			result := s.terminalCommand(session, frame)
			requestCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			_ = controller.TerminalWrite(requestCtx, session.id, result)
			cancel()
		case "exit":
			s.terminalEmit(session, "exit", frame.Status)
			return io.EOF
		case "error":
			s.terminalEmit(session, "error", frame.Error)
			return errors.New("terminal agent stopped")
		}
		return nil
	})
	if err != nil && !errors.Is(err, io.EOF) {
		s.terminalEmit(session, "error", "Terminalverbindung beendet")
	}
	s.closeTerminalSession(session.id)
}
func (s *Server) dispatchTerminalSession(rc *requestContext, user store.PublicUser) (dispatchResult, bool) {
	request := rc.request
	if !strings.HasPrefix(request.Method, "terminal.session.") {
		return dispatchResult{}, false
	}
	deny := func(code, message string) (dispatchResult, bool) {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: code, Message: message, Category: "permission"})), true
	}
	permissionAuthority1, permissionAuthorityErr1 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
	if permissionAuthorityErr1 != nil {
		return immediate(stateFailure(rc.request.ID, permissionAuthorityErr1)), true
	}
	if !permissionAuthority1.Found {
		return immediate(permissionDenied(rc.request.ID, "authenticated identity")), true
	}
	user = permissionAuthority1.User
	if user.Kind == store.PrincipalComposeVisitor || !authz.DecideSnapshot(permissionAuthority1, "nelvi.terminal.execute").Allowed || request.Context == nil || request.Context.AppInstanceID == "" || request.Context.WindowID == "" {
		return deny("TERMINAL_DENIED", "Terminalberechtigung oder Fensterkontext fehlt")
	}
	// Runtime selection changes only during host cutover, after all live sessions close.
	// Check at session admission, not on every keystroke.
	if request.Method == "terminal.session.open" || request.Method == "terminal.session.restore" {
		if raw, err := os.ReadFile("/nelvi/instance/runtime/host-plan.json"); err == nil && len(raw) <= 1<<20 {
			var plan struct {
				Schema                  string
				TerminalRuntimeDisabled bool
			}
			if json.Unmarshal(raw, &plan) == nil && plan.Schema == "nelvi.host-runtime-plan/v1" && plan.TerminalRuntimeDisabled {
				return deny("TERMINAL_UNAVAILABLE", "Terminal Runtime is disabled for this instance")
			}
		}
	}
	controller, err := s.terminalController()
	if err != nil {
		return deny("TERMINAL_UNAVAILABLE", err.Error())
	}
	var input struct {
		SessionID, Data, RequestID, Output, Error string
		Cols, Rows, Status                        int
	}
	if err := decode(request.Params, &input); err != nil {
		return immediate(invalidParams(request.ID, err)), true
	}
	if request.Method == "terminal.session.open" {
		if s.shuttingDown.Load() {
			return deny("TERMINAL_SHUTTING_DOWN", "Core wird beendet")
		}
		_, _, authSession, ok := rc.client.authSnapshot()
		if !ok || authSession.ID == "" {
			return deny("TERMINAL_DENIED", "Session fehlt")
		}
		if input.Cols < 2 || input.Cols > 500 || input.Rows < 2 || input.Rows > 200 {
			return immediate(invalidParams(request.ID, errors.New("terminal dimensions out of range"))), true
		}
		s.terminalsMu.Lock()
		byUser := s.terminalOpeningUsers[user.ID]
		duplicate := false
		for _, other := range s.terminals {
			if other.userID == user.ID {
				byUser++
			}
			if other.authSessionID == authSession.ID && other.appInstanceID == request.Context.AppInstanceID && other.windowID == request.Context.WindowID {
				duplicate = true
			}
		}
		if duplicate || byUser >= 6 || len(s.terminals)+s.terminalOpening >= 80 {
			s.terminalsMu.Unlock()
			return deny("TERMINAL_LIMIT", "Terminalsitzung existiert bereits oder maximale Anzahl erreicht")
		}
		if s.terminalOpeningUsers == nil {
			s.terminalOpeningUsers = make(map[string]int)
		}
		s.terminalOpening++
		s.terminalOpeningUsers[user.ID]++
		s.terminalsMu.Unlock()
		defer func() {
			s.terminalsMu.Lock()
			s.terminalOpening--
			s.terminalOpeningUsers[user.ID]--
			if s.terminalOpeningUsers[user.ID] == 0 {
				delete(s.terminalOpeningUsers, user.ID)
			}
			s.terminalsMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(rc.Context, 3*time.Minute)
		defer cancel()
		opened, err := controller.TerminalOpen(ctx, input.Cols, input.Rows)
		if err != nil {
			return immediate(applicationError(request.ID, "TERMINAL_OPEN_FAILED", err)), true
		}
		session := &terminalSession{id: opened.ID, userID: user.ID, orgID: user.OrganizationID, authSessionID: authSession.ID, workspaceHost: rc.client.workspaceHost, adminWorkspace: rc.client.adminWorkspace, browserLocale: requestLocale(request), appInstanceID: request.Context.AppInstanceID, windowID: request.Context.WindowID, owner: rc.client, pending: map[string]chan servicecontroller.TerminalFrame{}}
		s.terminalsMu.Lock()
		if s.terminals == nil {
			s.terminals = make(map[string]*terminalSession)
		}
		s.terminals[opened.ID] = session
		s.terminalsMu.Unlock()
		// The first PTY output must follow the RPC response on the same
		// WebSocket, otherwise the frontend has no session ID to route it.
		return dispatchResult{
			response:  protocol.OK(request.ID, map[string]any{"sessionId": opened.ID, "output": ""}),
			afterSend: func() { go s.terminalConsume(session) },
		}, true
	}
	session, ok := s.terminalOwned(rc, user, input.SessionID)
	if !ok {
		return deny("TERMINAL_SESSION_DENIED", "Terminalsitzung nicht gefunden oder gehört einem anderen Fenster")
	}
	switch request.Method {
	case "terminal.session.restore":
		session.mu.Lock()
		history := base64.StdEncoding.EncodeToString(session.output)
		session.mu.Unlock()
		return immediate(protocol.OK(request.ID, map[string]any{"sessionId": session.id, "output": history})), true
	case "terminal.session.write":
		session.mu.Lock()
		session.browserLocale = requestLocale(request)
		session.mu.Unlock()
		if len(input.Data) > 90<<10 {
			return immediate(invalidParams(request.ID, errors.New("terminal input too long"))), true
		}
		err = controller.TerminalWrite(rc.Context, session.id, servicecontroller.TerminalFrame{Type: "write", Data: input.Data})
	case "terminal.session.resize":
		err = controller.TerminalWrite(rc.Context, session.id, servicecontroller.TerminalFrame{Type: "resize", Cols: input.Cols, Rows: input.Rows})
	case "terminal.session.close":
		s.closeTerminalSession(session.id)
		return immediate(protocol.OK(request.ID, map[string]any{"closed": true})), true
	case "terminal.session.action.respond":
		session.mu.Lock()
		ch := session.pending[input.RequestID]
		if ch != nil {
			delete(session.pending, input.RequestID)
		}
		session.mu.Unlock()
		if ch == nil {
			return deny("TERMINAL_ACTION_NOT_FOUND", "App-Aktion abgelaufen")
		}
		select {
		case ch <- servicecontroller.TerminalFrame{Type: "result", Output: input.Output, Error: input.Error, Status: input.Status}:
		default:
		}
		return immediate(protocol.OK(request.ID, map[string]any{"accepted": true})), true
	default:
		return immediate(notFound(request.ID, "METHOD_NOT_FOUND", "Unknown terminal method")), true
	}
	if err != nil {
		return immediate(applicationError(request.ID, "TERMINAL_WRITE_FAILED", err)), true
	}
	return immediate(protocol.OK(request.ID, map[string]any{"sent": true})), true
}
func terminalLogicalPath(cwd, name string) string {
	if !strings.HasPrefix(cwd, "/") {
		cwd = "/"
	}
	if len(cwd) > 1024 {
		cwd = "/"
	}
	if name == "" {
		name = cwd
	}
	if strings.HasPrefix(name, "/") {
		return path.Clean(name)
	}
	return path.Clean(path.Join(cwd, name))
}
func terminalArgs(f servicecontroller.TerminalFrame, minimum int) error {
	if len(f.Args) < minimum || len(f.Args) > 32 {
		return errors.New("invalid command arguments")
	}
	for _, arg := range f.Args {
		if len(arg) > 1024 || strings.ContainsAny(arg, "\x00\r\n") {
			return errors.New("invalid command argument")
		}
	}
	return nil
}

// Use the same authorized listing as ls. The prefix is a virtual path,
// never a host or container filesystem path.
func terminalFileNames(out any, prefix, leaf string, foldersOnly, completing bool) []string {
	listing, _ := out.(FileListView)
	items := listing.Items
	lines := make([]string, 0, len(items))
	for _, item := range items {
		name := item.Name
		if item.DisplayName != "" {
			name = item.DisplayName
		}
		folder := item.Kind == store.FileKindFolder
		if name == "" || !strings.HasPrefix(name, leaf) || (foldersOnly && !folder) {
			continue
		}
		if completing && (strings.ContainsFunc(name, unicode.IsControl) || strings.Contains(name, "/")) {
			continue
		}
		if folder {
			name += "/"
		}
		lines = append(lines, prefix+name)
	}
	sort.Strings(lines)
	return lines
}

func terminalCompletionPath(cwd, word string) (directory, prefix, leaf string) {
	if i := strings.LastIndex(word, "/"); i >= 0 {
		prefix = word[:i+1]
		leaf = word[i+1:]
	} else {
		leaf = word
	}
	return terminalLogicalPath(cwd, prefix), prefix, leaf
}
func (s *Server) terminalCommand(session *terminalSession, f servicecontroller.TerminalFrame) servicecontroller.TerminalFrame {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result := servicecontroller.TerminalFrame{Type: "result", ID: f.ID}
	fail := func(message string) servicecontroller.TerminalFrame {
		result.Status = 1
		result.Error = message
		return result
	}
	session.mu.Lock()
	owner := session.owner
	browserLocale := session.browserLocale
	session.mu.Unlock()
	if owner == nil {
		return fail("Terminal disconnected")
	}
	ctx = adminWorkspaceContext(ctx, owner.adminWorkspace)
	user, ok, readErr := s.currentAuthenticatedUser(ctx, owner)
	if readErr != nil {
		return fail("State unavailable; retry.")
	}
	if !ok || owner.workspaceHost != session.workspaceHost || owner.adminWorkspace != session.adminWorkspace {
		return fail("permission denied")
	}
	allowed, hostErr := s.workspaceHostAllows(ctx, session.workspaceHost, user.OrganizationID)
	if hostErr != nil {
		return fail("State unavailable; retry.")
	}
	if !allowed {
		return fail("Workspace access denied")
	}
	if s.cfg.SafeMode || s.cfg.RecoveryMode {
		return fail("Terminal command unavailable in safe/recovery mode")
	}
	authority, authorityErr := s.store.AuthorizationSnapshot(ctx, user.ID, user.OrganizationID, "")
	if authorityErr != nil {
		return fail("State unavailable; retry.")
	}
	user = authority.User
	_, _, authSession, valid := owner.authSnapshot()
	if !ok || !valid || user.ID != session.userID || user.OrganizationID != session.orgID || authSession.ID != session.authSessionID || !authz.DecideSnapshot(authority, "nelvi.terminal.execute").Allowed {
		return fail("permission denied")
	}
	if err := terminalArgs(f, 0); err != nil {
		return fail(err.Error())
	}
	req := protocol.Request{ID: "terminal-" + f.ID, Context: &protocol.ClientContext{AppID: "nelvi.terminal", AppInstanceID: session.appInstanceID, WindowID: session.windowID, Locale: browserLocale}}
	var names userFolderNames
	if authz.DecideSnapshot(authority, "nelvi.files.use").Allowed || authz.DecideSnapshot(authority, "nelvi.files.manage").Allowed {
		switch f.Command {
		case "pwd", "cd", "ls", "cat", "mkdir", "rm", "cp", "mv", "complete":
			if err := s.ensureDefaultUserFolders(ctx, req, user); err != nil {
				return fail(err.Error())
			}
			var folderErr error
			locale, localeErr := s.resolveLocale(ctx, user, browserLocale)
			if localeErr != nil {
				return fail("State unavailable; retry.")
			}
			names, folderErr = s.userFolderNames(ctx, user, locale)
			if folderErr != nil {
				return fail("State unavailable; retry.")
			}
		}
	}
	relative := func(idx int) string {
		if len(f.Args) <= idx {
			return terminalLogicalPath(f.CWD, "")
		}
		return names.canonicalPath(terminalLogicalPath(f.CWD, f.Args[idx]))
	}
	filesOK := func() bool {
		return authz.DecideSnapshot(authority, "nelvi.files.use").Allowed || authz.DecideSnapshot(authority, "nelvi.files.manage").Allowed
	}
	callFiles := func(method string, params any) (any, error) {
		data, _ := json.Marshal(params)
		req.Method = method
		req.Params = data
		rc := &requestContext{Context: ctx, server: s, client: owner, request: req}
		response, handled := s.dispatchFiles(rc, user)
		if !handled {
			return nil, errors.New("file operation unavailable")
		}
		if !response.response.OK {
			if response.response.Error != nil {
				return nil, errors.New(response.response.Error.Message)
			}
			return nil, errors.New("file operation failed")
		}
		return response.response.Result, nil
	}
	switch f.Command {
	case "help":
		result.Output = "Nelvi: ls cd pwd cat mkdir rm cp mv whoami apps list|open ps kill org list help clear\n"
		return result
	case "whoami":
		result.Output = fmt.Sprintf("%s (%s) role=%s\n", user.DisplayName, user.Username, user.Role)
		return result
	case "pwd":
		result.Output = names.displayPath(terminalLogicalPath(f.CWD, "")) + "\n"
		return result
	case "cd", "ls", "cat", "mkdir", "rm", "cp", "mv", "complete":
		if !filesOK() {
			return fail("nelvi.files.use required")
		}
		switch f.Command {
		case "complete":
			if len(f.Args) != 2 {
				return fail("invalid completion arguments")
			}
			switch f.Args[0] {
			case "ls", "cd", "cat", "mkdir", "rm", "cp", "mv":
			default:
				return fail("invalid completion command")
			}
			directory, prefix, leaf := terminalCompletionPath(f.CWD, f.Args[1])
			out, err := callFiles("files.list", map[string]any{"scope": "user", "path": names.canonicalPath(directory)})
			if err != nil {
				return fail(err.Error())
			}
			var output strings.Builder
			for _, name := range terminalFileNames(out, prefix, leaf, f.Args[0] == "cd" || f.Args[0] == "mkdir", true) {
				if output.Len()+len(name)+1 > 64<<10 {
					// Do not present a truncated list as a unique match.
					return fail("too many completion matches")
				}
				output.WriteString(name + "\n")
			}
			result.Output = output.String()
			return result
		case "ls":
			out, err := callFiles("files.list", map[string]any{"scope": "user", "path": relative(0)})
			if err != nil {
				return fail(err.Error())
			}
			lines := terminalFileNames(out, "", "", false, false)
			result.Output = strings.Join(lines, "\n")
			if result.Output != "" {
				result.Output += "\n"
			}
			return result
		case "cd":
			target := relative(0)
			if len(f.Args) == 0 {
				target = "/"
			}
			if target != "/" {
				item, ok, storageReadErr1 := s.lookupFile(ctx, req, user, "", "user", target, "", "")
				if storageReadErr1 != nil {
					return fail("State unavailable; retry.")
				}

				var fileCondition1 bool
				var fileReadErr1 error
				fileCondition1 = !ok || item.Kind != store.FileKindFolder
				if !fileCondition1 {
					fileCondition1, fileReadErr1 = s.canReadFile(ctx, req, user, item)
					if fileReadErr1 != nil {
						return fail("State unavailable; retry.")
					}
					fileCondition1 = !fileCondition1
				}
				if fileCondition1 {
					return fail("directory not found or permission denied")
				}
			}
			result.Output = target
			return result
		case "cat":
			if err := terminalArgs(f, 1); err != nil {
				return fail("cat requires a path")
			}
			item, ok, storageReadErr2 := s.lookupFile(ctx, req, user, "", "user", relative(0), "", "")
			if storageReadErr2 != nil {
				return fail("State unavailable; retry.")
			}

			var fileCondition2 bool
			var fileReadErr2 error
			fileCondition2 = !ok || item.Kind != store.FileKindFile
			if !fileCondition2 {
				fileCondition2, fileReadErr2 = s.canReadFile(ctx, req, user, item)
				if fileReadErr2 != nil {
					return fail("State unavailable; retry.")
				}
				fileCondition2 = !fileCondition2
			}
			if fileCondition2 {
				return fail("file not found or permission denied")
			}
			if item.Size > 64<<10 {
				return fail("file is too large for terminal output")
			}
			reader, err := s.fileBlobs.Open(item.BlobKey)
			if err != nil {
				return fail("file content unavailable")
			}
			defer reader.Close()
			data, err := io.ReadAll(io.LimitReader(reader, (64<<10)+1))
			if err != nil {
				return fail("file content unavailable")
			}
			if len(data) > 64<<10 {
				return fail("file content exceeds terminal limit")
			}
			result.Output = string(data)
			return result
		case "mkdir":
			if err := terminalArgs(f, 1); err != nil {
				return fail("mkdir requires a path")
			}
			_, err := callFiles("files.folder.create", map[string]any{"scope": "user", "path": relative(0)})
			if err != nil {
				return fail(err.Error())
			}
			return result
		case "rm", "mv", "cp":
			if err := terminalArgs(f, map[string]int{"rm": 1, "mv": 2, "cp": 2}[f.Command]); err != nil {
				return fail(err.Error())
			}
			item, ok, storageReadErr3 := s.lookupFile(ctx, req, user, "", "user", relative(0), "", "")
			if storageReadErr3 != nil {
				return fail("State unavailable; retry.")
			}

			var fileCondition3 bool
			var fileReadErr3 error
			fileCondition3 = !ok
			if !fileCondition3 {
				fileCondition3, fileReadErr3 = s.canReadFile(ctx, req, user, item)
				if fileReadErr3 != nil {
					return fail("State unavailable; retry.")
				}
				fileCondition3 = !fileCondition3
			}
			if fileCondition3 {
				return fail("file not found or permission denied")
			}
			method := "files.delete"
			params := map[string]any{"id": item.ID}
			if f.Command == "mv" {
				method = "files.move"
				params["path"] = relative(1)
			}
			if f.Command == "cp" {
				method = "files.copy"
				params["path"] = relative(1)
			}
			_, err := callFiles(method, params)
			if err != nil {
				return fail(err.Error())
			}
			return result
		}
	case "org":
		if len(f.Args) != 1 || f.Args[0] != "list" {
			return fail("usage: org list")
		}
		orgs, err := s.workspaceHostOrganizations(ctx, session.workspaceHost, user.ID)
		if err != nil {
			return fail("State unavailable; retry.")
		}
		var lines []string
		for _, organization := range orgs {
			lines = append(lines, organization.ID+"  "+organization.Name)
		}
		result.Output = strings.Join(lines, "\n") + "\n"
		return result
	case "apps":
		if len(f.Args) == 1 && f.Args[0] == "list" {
			catalog, err := s.appCatalog(ctx, user)
			if err != nil {
				return fail("app catalog unavailable")
			}
			items, _ := catalog["apps"].([]map[string]any)
			lines := make([]string, 0, len(items))
			for _, entry := range items {
				app, _ := json.Marshal(entry["app"])
				var def struct {
					Definition struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"definition"`
					ID   string `json:"id"`
					Name string `json:"name"`
				}
				_ = json.Unmarshal(app, &def)
				if def.Definition.ID != "" {
					lines = append(lines, def.Definition.ID+"  "+def.Definition.Name)
				} else if def.ID != "" {
					lines = append(lines, def.ID+"  "+def.Name)
				}
			}
			sort.Strings(lines)
			result.Output = strings.Join(lines, "\n") + "\n"
			return result
		}
		if len(f.Args) == 2 && f.Args[0] == "open" {
			allowed, readErr := s.appResourceAuthorizedForUser(ctx, user, f.Args[1])
			if readErr != nil {
				return fail("state unavailable")
			}
			if !allowed {
				return fail("app not found or permission denied")
			}
			return s.terminalBrowserCommand(session, f)
		}
		return fail("usage: apps list | apps open <appId>")
	case "ps", "kill":
		return s.terminalBrowserCommand(session, f)
	}
	return fail("unknown Nelvi command")
}
func (s *Server) terminalBrowserCommand(session *terminalSession, f servicecontroller.TerminalFrame) servicecontroller.TerminalFrame {
	result := servicecontroller.TerminalFrame{Type: "result", ID: f.ID, Status: 1}
	reply := make(chan servicecontroller.TerminalFrame, 1)
	session.mu.Lock()
	if session.owner == nil {
		session.mu.Unlock()
		result.Error = "Terminal disconnected"
		return result
	}
	session.pending[f.ID] = reply
	session.mu.Unlock()
	defer func() { session.mu.Lock(); delete(session.pending, f.ID); session.mu.Unlock() }()
	s.terminalEmit(session, "action", map[string]any{"requestId": f.ID, "command": f.Command, "args": f.Args})
	select {
	case response, ok := <-reply:
		if ok {
			response.ID = f.ID
			return response
		}
		result.Error = "Terminal session closed"
		return result
	case <-time.After(60 * time.Second):
		result.Error = "Workspace operation timed out"
		return result
	}
}
