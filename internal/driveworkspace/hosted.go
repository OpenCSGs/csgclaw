package driveworkspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// HostedWorkspace remembers whether this sandbox is an owner-only CSGHub workspace.
// Shared CSGClaw runtimes and personal workspaces can use the same image and environment.
type HostedWorkspace struct {
	mu            sync.Mutex
	name, account string
	err           error
	retryAt       time.Time
}

func (w *HostedWorkspace) Check(ctx context.Context, s Session, name, ownerUUID string) error {
	if name == "" || ownerUUID == "" || ownerUUID != s.account.UserUUID {
		return ErrDriveDenied
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	account := s.accountKey()
	if w.name == name && w.account == account && (w.err == nil || time.Now().Before(w.retryAt)) {
		return w.err
	}
	lookup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := s.checkWorkspaceInstance(lookup, name)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	w.name, w.account, w.err = name, account, err
	// An instance may still be provisioning, or the catalog may be temporarily unavailable.
	w.retryAt = time.Now().Add(10 * time.Second)
	return err
}

func (s Session) checkWorkspaceInstance(ctx context.Context, name string) error {
	const per = 100
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/api/v1/agent/instances?type=csgclaw-workspace&kind=runtime&source=platform&editable=true&per=%d&page=%d", s.account.BaseURL, per, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+s.accessKey)
		req.Header.Set("Accept", "application/json")
		resp, err := driveHTTPClient.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return ErrDriveDenied
			}
			return fmt.Errorf("Hub workspace lookup returned HTTP %d", resp.StatusCode)
		}
		var result struct {
			Data []struct {
				ContentID string `json:"content_id"`
				Type      string `json:"type"`
				Kind      string `json:"kind"`
				Source    string `json:"source"`
				Editable  bool   `json:"editable"`
			} `json:"data"`
			Total int `json:"total"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&result)
		resp.Body.Close()
		if err != nil {
			return err
		}
		for _, item := range result.Data {
			if item.ContentID == name && item.Type == "csgclaw-workspace" && item.Kind == "runtime" && item.Source == "platform" && item.Editable {
				return nil
			}
		}
		if len(result.Data) < per || page*per >= result.Total {
			return ErrDriveDenied
		}
	}
}
