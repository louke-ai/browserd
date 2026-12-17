package cdp

import (
	"context"
	"fmt"
	"strings"
)

// FrameInfo describes a frame node returned by Page.getFrameTree.
type FrameInfo struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url"`
}

type frameTreeNode struct {
	Frame       FrameInfo       `json:"frame"`
	ChildFrames []frameTreeNode `json:"childFrames,omitempty"`
}

// GetFrames flattens Page.getFrameTree into a list of all frames in the active tab.
func (c *Client) GetFrames(ctx context.Context) ([]FrameInfo, error) {
	var res struct {
		FrameTree frameTreeNode `json:"frameTree"`
	}
	if err := c.Call(ctx, "Page.getFrameTree", nil, &res); err != nil {
		return nil, fmt.Errorf("get frame tree: %w", err)
	}
	var out []FrameInfo
	var walk func(n frameTreeNode)
	walk = func(n frameTreeNode) {
		if n.Frame.ID != "" {
			out = append(out, n.Frame)
		}
		for _, ch := range n.ChildFrames {
			walk(ch)
		}
	}
	walk(res.FrameTree)
	return out, nil
}

// CreateIsolatedWorld creates a dedicated isolated execution world inside frameID
// and returns its executionContextId without calling Runtime.enable.
func (c *Client) CreateIsolatedWorld(ctx context.Context, frameID string) (int64, error) {
	var res struct {
		ExecutionContextID int64 `json:"executionContextId"`
	}
	params := map[string]any{
		"frameId":             frameID,
		"worldName":           "louke_automation_world",
		"grantUniveralAccess": true,
	}
	if err := c.Call(ctx, "Page.createIsolatedWorld", params, &res); err != nil {
		return 0, fmt.Errorf("create isolated world for frame %q: %w", frameID, err)
	}
	if res.ExecutionContextID <= 0 {
		return 0, fmt.Errorf("create isolated world returned invalid context id %d", res.ExecutionContextID)
	}
	return res.ExecutionContextID, nil
}

// ResolveFrameContext locates a child frame by CSS selector (for an <iframe> element)
// or by URL/name substring, then returns its frameID and isolated executionContextId.
func (c *Client) ResolveFrameContext(ctx context.Context, frameSelector, urlContains string) (string, int64, error) {
	var frameID string
	if strings.TrimSpace(frameSelector) != "" {
		backendID, err := c.QuerySelectorBackendNode(ctx, frameSelector)
		if err != nil {
			return "", 0, fmt.Errorf("locate iframe %q: %w", frameSelector, err)
		}
		var desc struct {
			Node struct {
				FrameID         string `json:"frameId"`
				ContentDocument *struct {
					FrameID string `json:"frameId"`
				} `json:"contentDocument,omitempty"`
			} `json:"node"`
		}
		if err := c.Call(ctx, "DOM.describeNode", map[string]any{
			"backendNodeId": backendID,
			"depth":         1,
			"pierce":        true,
		}, &desc); err != nil {
			return "", 0, fmt.Errorf("describe iframe node %q: %w", frameSelector, err)
		}
		if desc.Node.ContentDocument != nil && desc.Node.ContentDocument.FrameID != "" {
			frameID = desc.Node.ContentDocument.FrameID
		} else if desc.Node.FrameID != "" {
			frameID = desc.Node.FrameID
		}
	}

	if frameID == "" && strings.TrimSpace(urlContains) != "" {
		frames, err := c.GetFrames(ctx)
		if err != nil {
			return "", 0, err
		}
		needle := strings.ToLower(strings.TrimSpace(urlContains))
		for _, f := range frames {
			if strings.Contains(strings.ToLower(f.URL), needle) || strings.Contains(strings.ToLower(f.Name), needle) {
				frameID = f.ID
				break
			}
		}
	}

	if frameID == "" {
		return "", 0, fmt.Errorf("matching frame not found (selector=%q, url_contains=%q)", frameSelector, urlContains)
	}

	ctxID, err := c.CreateIsolatedWorld(ctx, frameID)
	if err != nil {
		return "", 0, err
	}
	return frameID, ctxID, nil
}
