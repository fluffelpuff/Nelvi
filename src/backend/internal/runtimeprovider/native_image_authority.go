package runtimeprovider

import (
	"context"
	"errors"
	"net/http"
	"time"
)

const NativeImageApprovalPath = "/_nelvi/internal/runtime/native-images/approval"

func (c ControllerClient) NativeImageApproval(ctx context.Context, ref string) (string, error) {
	client := http.Client{Timeout: 2 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.HTTP = &client
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var result struct {
		ImageID string `json:"imageId"`
	}
	if err := c.post(ctx, NativeImageApprovalPath, map[string]string{"reference": ref}, &result); err != nil || result.ImageID == "" {
		return "", errors.New("native image approval unavailable")
	}
	return result.ImageID, nil
}
