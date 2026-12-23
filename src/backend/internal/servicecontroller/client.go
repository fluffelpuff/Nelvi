package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is the Core-side client for the trusted, private service controller.
// Its endpoint must be operator-configured to the internal controller network.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

func NewClient(baseURL, token string, client *http.Client) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed == nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("service controller URL must be an absolute HTTP(S) URL without credentials, query or fragment")
	}
	if len(strings.TrimSpace(token)) < 32 {
		return nil, errors.New("service controller token must contain at least 32 characters")
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &Client{baseURL: baseURL, token: strings.TrimSpace(token), http: client}, nil
}

func (c *Client) Deploy(ctx context.Context, artifact []byte, deploymentContext DeploymentContext) (Deployment, error) {
	var out Deployment
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/services/deploy", bytes.NewReader(artifact))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/vnd.nelvi.nservice")
	req.Header.Set("X-Nelvi-Service-Instance-ID", deploymentContext.InstanceID)
	req.Header.Set("X-Nelvi-Service-Token", deploymentContext.ServiceToken)
	if deploymentContext.SystemImage.Reference != "" {
		req.Header.Set("X-Nelvi-System-Image", deploymentContext.SystemImage.Reference)
		req.Header.Set("X-Nelvi-System-Artifact", deploymentContext.SystemImage.ArtifactSHA256)
		req.Header.Set("X-Nelvi-System-Data-Path", deploymentContext.SystemImage.DataPath)
	}
	if deploymentContext.StartNow {
		req.Header.Set("X-Nelvi-Service-Start-Now", "true")
	}
	if deploymentContext.OrganizationID != "" {
		req.Header.Set("X-Nelvi-Organization-ID", deploymentContext.OrganizationID)
	}
	if deploymentContext.UserID != "" {
		req.Header.Set("X-Nelvi-User-ID", deploymentContext.UserID)
	}
	err = c.do(req, &out)
	return out, err
}

// CheckNativeUpdate asks the existing private service controller to consult
// the Native Runtime Manager. A missing or ambiguous reply is not success.
func (c *Client) CheckNativeUpdate(ctx context.Context) (NativeUpdateStatus, error) {
	var out NativeUpdateStatus
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/native-runtime/update", nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if err = c.do(req, &out); err != nil {
		return NativeUpdateStatus{}, err
	}
	if out.Status != "current" || out.SessionRecordVersion < 1 {
		return NativeUpdateStatus{}, errors.New("NATIVE_UPDATE_RESULT_UNVERIFIED")
	}
	return out, nil
}

func (c *Client) List(ctx context.Context) ([]ServiceStatus, error) {
	var out struct {
		Services []ServiceStatus `json:"services"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/services", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if err := c.do(req, &out); err != nil {
		return nil, err
	}
	return out.Services, nil
}

// WaitForChange long-polls the controller; the caller's client timeout must
// exceed the controller's wait.
func (c *Client) WaitForChange(ctx context.Context, cursor string) (ChangeNotice, error) {
	var out ChangeNotice
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/service-changes?cursor="+url.QueryEscape(cursor), nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	err = c.do(req, &out)
	return out, err
}

func (c *Client) Get(ctx context.Context, serviceID, instanceID string) (ServiceStatus, error) {
	var out ServiceStatus
	endpoint := c.baseURL + "/v1/services/" + url.PathEscape(serviceID)
	if instanceID != "" {
		endpoint += "?instanceId=" + url.QueryEscape(instanceID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	err = c.do(req, &out)
	return out, err
}

func (c *Client) Action(ctx context.Context, serviceID, instanceID, action string) error {
	if action != "start" && action != "stop" && action != "restart" && action != "remove" {
		return errors.New("unsupported service action")
	}
	if action == "remove" && strings.TrimSpace(instanceID) == "" {
		return errors.New("remove requires an exact instanceId")
	}
	endpoint := c.baseURL + "/v1/services/" + url.PathEscape(serviceID) + "/" + action
	if instanceID != "" {
		endpoint += "?instanceId=" + url.QueryEscape(instanceID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return c.do(req, nil)
}

func (c *Client) Diagnostics(ctx context.Context, serviceID, instanceID string) (ServiceDiagnostics, error) {
	var out ServiceDiagnostics
	endpoint := c.baseURL + "/v1/services/" + url.PathEscape(serviceID) + "/inspect"
	if instanceID != "" {
		endpoint += "?instanceId=" + url.QueryEscape(instanceID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	err = c.do(req, &out)
	return out, err
}

func (c *Client) Logs(ctx context.Context, serviceID, instanceID string, tail int) (string, error) {
	endpoint := c.baseURL + "/v1/services/" + url.PathEscape(serviceID) + "/logs?tail=" + fmt.Sprint(tail)
	if instanceID != "" {
		endpoint += "&instanceId=" + url.QueryEscape(instanceID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("service controller returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

func (c *Client) do(req *http.Request, target any) error {
	response, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("service controller request failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxDeployBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxDeployBody {
		return errors.New("service controller response exceeded size limit")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var apiErr struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &apiErr)
		if apiErr.Message == "" {
			apiErr.Message = strings.TrimSpace(string(body))
		}
		return &APIError{Status: response.StatusCode, Code: apiErr.Code, Message: apiErr.Message}
	}
	if target == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decode service controller response: %w", err)
	}
	return nil
}

// APIError preserves the controller's authenticated structured failure code.
type APIError struct {
	Status        int
	Code, Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("service controller returned HTTP %d (%s): %s", e.Status, e.Code, e.Message)
}
