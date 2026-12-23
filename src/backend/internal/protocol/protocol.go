package protocol

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

const (
	Name          = "nelvi/1"
	SchemaVersion = "1.0.0"
)

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	methodPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
)

type Header struct {
	Protocol string `json:"protocol"`
	Type     string `json:"type"`
	ID       string `json:"id,omitempty"`
}

type ClientInfo struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	Platform         string `json:"platform,omitempty"`
	Kind             string `json:"kind,omitempty"`
	InstallationID   string `json:"installationId,omitempty"`
	ClientInstanceID string `json:"clientInstanceId,omitempty"`
}

type WorkspaceResume struct {
	SessionID       string `json:"sessionId"`
	LeaseGeneration uint64 `json:"leaseGeneration"`
}

type Resume struct {
	SessionToken    string           `json:"sessionToken,omitempty"`
	LastEventCursor uint64           `json:"lastEventCursor,omitempty"`
	Workspace       *WorkspaceResume `json:"workspace,omitempty"`
}

type Hello struct {
	Protocol  string     `json:"protocol"`
	Type      string     `json:"type"`
	ID        string     `json:"id"`
	Supported []string   `json:"supported"`
	Client    ClientInfo `json:"client"`
	Resume    *Resume    `json:"resume,omitempty"`
}

type ServerInfo struct {
	Version        string `json:"version"`
	Build          string `json:"build"`
	ReleaseType    string `json:"releaseType"`
	BuildMode      string `json:"buildMode"`
	Implementation string `json:"implementation"`
}

type Capabilities struct {
	Requests         bool `json:"requests"`
	Events           bool `json:"events"`
	Streams          bool `json:"streams"`
	Progress         bool `json:"progress"`
	Cancel           bool `json:"cancel"`
	Reconnect        bool `json:"reconnect"`
	EventReplay      bool `json:"eventReplay"`
	WorkspaceSession bool `json:"workspaceSession"`
}

type HeartbeatConfig struct {
	IntervalMs int64 `json:"intervalMs"`
	TimeoutMs  int64 `json:"timeoutMs"`
}

// WorkspaceContext reports the transport-level workspace ownership established
// during hello/resume. Authentication and workspace ownership intentionally
// remain separate protocol concepts.
type WorkspaceContext struct {
	ResumeAttempted bool      `json:"resumeAttempted,omitempty"`
	Attached        bool      `json:"attached"`
	Resumed         bool      `json:"resumed,omitempty"`
	SessionID       string    `json:"sessionId,omitempty"`
	LeaseGeneration uint64    `json:"leaseGeneration,omitempty"`
	ExpiresAt       time.Time `json:"expiresAt,omitempty"`
	RenewAt         time.Time `json:"renewAt,omitempty"`
	Error           *Error    `json:"error,omitempty"`
}

type Identity struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}

type SessionContext struct {
	ID             string    `json:"id,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
	Authenticated  bool      `json:"authenticated"`
	Resumed        bool      `json:"resumed,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt,omitempty"`
	User           *Identity `json:"user,omitempty"`
}

type ReplayInfo struct {
	RequestedCursor uint64 `json:"requestedCursor"`
	EarliestCursor  uint64 `json:"earliestCursor,omitempty"`
	LatestCursor    uint64 `json:"latestCursor,omitempty"`
	Count           int    `json:"count"`
	Gap             bool   `json:"gap"`
}

type Welcome struct {
	Protocol     string           `json:"protocol"`
	Type         string           `json:"type"`
	ID           string           `json:"id"`
	Version      string           `json:"version"`
	ConnectionID string           `json:"connectionId"`
	Server       ServerInfo       `json:"server"`
	Capabilities Capabilities     `json:"capabilities"`
	Heartbeat    HeartbeatConfig  `json:"heartbeat"`
	Session      SessionContext   `json:"session"`
	Workspace    WorkspaceContext `json:"workspace"`
	Replay       ReplayInfo       `json:"replay"`
	Time         time.Time        `json:"time"`
}

type ClientContext struct {
	Locale        string `json:"locale,omitempty"`
	Timezone      string `json:"timezone,omitempty"`
	BundleID      string `json:"bundleId,omitempty"`
	AppID         string `json:"appId,omitempty"`
	AppInstanceID string `json:"appInstanceId,omitempty"`
	WindowID      string `json:"windowId,omitempty"`
	WindowType    string `json:"windowType,omitempty"`
	// ComposeGrant is an ephemeral Core-issued, per-connection app scope.
	ComposeGrant string `json:"composeGrant,omitempty"`
}

type Request struct {
	Protocol       string          `json:"protocol"`
	Type           string          `json:"type"`
	ID             string          `json:"id"`
	Method         string          `json:"method"`
	Params         json.RawMessage `json:"params,omitempty"`
	Context        *ClientContext  `json:"context,omitempty"`
	TimeoutMs      int64           `json:"timeoutMs,omitempty"`
	IdempotencyKey string          `json:"idempotencyKey,omitempty"`
}

type AuthContext struct {
	Authenticated  bool      `json:"authenticated"`
	User           *Identity `json:"user,omitempty"`
	SessionID      string    `json:"sessionId,omitempty"`
	OrganizationID string    `json:"organizationId,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt,omitempty"`
}

type MessageContext struct {
	ConnectionID string         `json:"connectionId"`
	Auth         AuthContext    `json:"auth"`
	Client       *ClientContext `json:"client,omitempty"`
}

type ResponseMeta struct {
	TraceID    string    `json:"traceId"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMs int64     `json:"durationMs"`
}

type Response struct {
	Protocol string          `json:"protocol"`
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	OK       bool            `json:"ok"`
	Result   any             `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
	Context  *MessageContext `json:"context,omitempty"`
	Meta     *ResponseMeta   `json:"meta,omitempty"`
	Time     time.Time       `json:"time"`
}

type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	MessageKey string `json:"messageKey,omitempty"`
	Category   string `json:"category"`
	Retryable  bool   `json:"retryable"`
	Details    any    `json:"details,omitempty"`
}

type ProtocolError struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	ID       string    `json:"id,omitempty"`
	Error    Error     `json:"error"`
	Fatal    bool      `json:"fatal"`
	Time     time.Time `json:"time"`
}

type Event struct {
	Protocol       string          `json:"protocol"`
	Type           string          `json:"type"`
	ID             string          `json:"id"`
	Cursor         uint64          `json:"cursor"`
	Topic          string          `json:"topic"`
	OrganizationID string          `json:"organizationId,omitempty"`
	Data           any             `json:"data,omitempty"`
	Replay         bool            `json:"replay,omitempty"`
	Context        *MessageContext `json:"context,omitempty"`
	Time           time.Time       `json:"time"`
}

type ProgressValue struct {
	Current float64 `json:"current,omitempty"`
	Total   float64 `json:"total,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	Phase   string  `json:"phase,omitempty"`
	Message string  `json:"message,omitempty"`
	Data    any     `json:"data,omitempty"`
}

type Progress struct {
	Protocol  string        `json:"protocol"`
	Type      string        `json:"type"`
	RequestID string        `json:"requestId"`
	Sequence  uint64        `json:"sequence"`
	Progress  ProgressValue `json:"progress"`
	Time      time.Time     `json:"time"`
}

type Cancel struct {
	Protocol  string `json:"protocol"`
	Type      string `json:"type"`
	ID        string `json:"id"`
	RequestID string `json:"requestId"`
	Reason    string `json:"reason,omitempty"`
}

type CancelAck struct {
	Protocol  string    `json:"protocol"`
	Type      string    `json:"type"`
	ID        string    `json:"id"`
	RequestID string    `json:"requestId"`
	Accepted  bool      `json:"accepted"`
	Time      time.Time `json:"time"`
}

type StreamDescriptor struct {
	StreamID    string         `json:"streamId"`
	Direction   string         `json:"direction"`
	ContentType string         `json:"contentType"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type StreamChunk struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	StreamID string    `json:"streamId"`
	Sequence uint64    `json:"sequence"`
	Data     any       `json:"data"`
	Time     time.Time `json:"time"`
}

type StreamEnd struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	StreamID string    `json:"streamId"`
	Sequence uint64    `json:"sequence"`
	Summary  any       `json:"summary,omitempty"`
	Time     time.Time `json:"time"`
}

type StreamError struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	StreamID string    `json:"streamId"`
	Error    Error     `json:"error"`
	Time     time.Time `json:"time"`
}

type StreamCancel struct {
	Protocol string `json:"protocol"`
	Type     string `json:"type"`
	ID       string `json:"id"`
	StreamID string `json:"streamId"`
	Reason   string `json:"reason,omitempty"`
}

type StreamCancelAck struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	ID       string    `json:"id"`
	StreamID string    `json:"streamId"`
	Accepted bool      `json:"accepted"`
	Time     time.Time `json:"time"`
}

type Heartbeat struct {
	Protocol string    `json:"protocol"`
	Type     string    `json:"type"`
	ID       string    `json:"id"`
	Sequence uint64    `json:"sequence"`
	Time     time.Time `json:"time"`
}

type HeartbeatAck struct {
	Protocol   string    `json:"protocol"`
	Type       string    `json:"type"`
	ID         string    `json:"id"`
	Sequence   uint64    `json:"sequence"`
	ClientTime time.Time `json:"clientTime,omitempty"`
}

func OK(id string, result any) Response {
	return Response{Protocol: Name, Type: "response", ID: id, OK: true, Result: result, Time: time.Now().UTC()}
}

func Fail(id, code, message string) Response {
	return FailWith(id, Error{Code: code, Message: message, Category: "application", Retryable: false})
}

func FailWith(id string, err Error) Response {
	return Response{Protocol: Name, Type: "response", ID: id, OK: false, Error: &err, Time: time.Now().UTC()}
}

func NewProtocolError(id, code, message string, fatal bool) ProtocolError {
	return ProtocolError{
		Protocol: Name,
		Type:     "protocol.error",
		ID:       id,
		Error:    Error{Code: code, Message: message, Category: "protocol", Retryable: false},
		Fatal:    fatal,
		Time:     time.Now().UTC(),
	}
}

func ValidateID(id string) bool {
	return id == strings.TrimSpace(id) && idPattern.MatchString(id)
}
func ValidateMethod(method string) bool {
	return method == strings.TrimSpace(method) && len(method) <= 128 && methodPattern.MatchString(method)
}
func ValidateIdempotencyKey(key string) bool {
	if key == "" {
		return true
	}
	return key == strings.TrimSpace(key) && idPattern.MatchString(key)
}

func Supports(supported []string) bool {
	for _, item := range supported {
		if strings.TrimSpace(item) == Name {
			return true
		}
	}
	return false
}
