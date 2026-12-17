package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"browserd/internal/automation"
)

func resolveUploadPaths(ctx context.Context, paths []string) ([]string, error) {
	resolved := make([]string, 0, len(paths))
	for _, rawPath := range paths {
		trimmed := strings.TrimSpace(rawPath)
		if trimmed == "" {
			continue
		}
		var localPath string
		if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			downloaded, err := downloadURLForUpload(ctx, trimmed)
			if err != nil {
				return nil, err
			}
			localPath = downloaded
		} else {
			if !filepath.IsAbs(trimmed) {
				return nil, fmt.Errorf("upload_file requires absolute local file path or http/https URL, got %q", trimmed)
			}
			localPath = filepath.Clean(trimmed)
		}
		info, err := os.Stat(localPath)
		if err != nil {
			return nil, fmt.Errorf("inspect upload file %q: %w", localPath, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("upload_file requires regular file: %q", localPath)
		}
		resolved = append(resolved, localPath)
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("upload_file requires at least one file path")
	}
	return resolved, nil
}

// UploadFileViaChooser clicks a trigger button while CDP Page.setInterceptFileChooserDialog is enabled,
// silently intercepting the native OS file chooser and injecting paths via DOM.setFileInputFiles.
// This universally handles sites that dynamically create <input type="file"> on click.
func (s *Session) UploadFileViaChooser(ctx context.Context, loc automation.Locator, frame string, paths []string) error {
	resolved, err := resolveUploadPaths(ctx, paths)
	if err != nil {
		return err
	}
	client := s.ActiveClient()
	if client == nil {
		return fmt.Errorf("session has no active CDP client")
	}

	ch, unsub := client.Subscribe("Page.fileChooserOpened")
	defer unsub()

	if err := client.Call(ctx, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil); err != nil {
		return fmt.Errorf("enable file chooser interception: %w", err)
	}
	defer func() {
		disCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.Call(disCtx, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": false}, nil)
	}()

	if err := s.Click(ctx, loc, frame, automation.ClickOptions{Button: "left", ClickCount: 1, Human: true}); err != nil {
		return fmt.Errorf("click file chooser trigger: %w", err)
	}

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return fmt.Errorf("timed out waiting for Page.fileChooserOpened after clicking trigger")
	case raw, ok := <-ch:
		if !ok {
			return fmt.Errorf("CDP file chooser event channel closed")
		}
		var evt struct {
			FrameID       string `json:"frameId"`
			Mode          string `json:"mode"`
			BackendNodeID int64  `json:"backendNodeId"`
		}
		if err := json.Unmarshal(raw, &evt); err != nil {
			return fmt.Errorf("parse Page.fileChooserOpened: %w", err)
		}
		if evt.BackendNodeID <= 0 {
			return fmt.Errorf("Page.fileChooserOpened did not include a valid backendNodeId")
		}
		return client.SetFileInputFilesByBackendNode(ctx, evt.BackendNodeID, resolved)
	}
}
