package cdp

import (
	"context"
)

// AXValueSourceType represents the source of an AX value.
type AXValueSourceType string

// AXValue represents an accessibility property value.
type AXValue struct {
	Type  string      `json:"type"`
	Value interface{} `json:"value,omitempty"`
}

// AXProperty represents an accessibility property name/value pair.
type AXProperty struct {
	Name  string  `json:"name"`
	Value AXValue `json:"value"`
}

// AXNode represents a Chromium accessibility node returned by Accessibility.getFullAXTree.
type AXNode struct {
	NodeID           string       `json:"nodeId"`
	Ignored          bool         `json:"ignored"`
	Role             *AXValue     `json:"role,omitempty"`
	Name             *AXValue     `json:"name,omitempty"`
	Description      *AXValue     `json:"description,omitempty"`
	Value            *AXValue     `json:"value,omitempty"`
	Properties       []AXProperty `json:"properties,omitempty"`
	ChildIDs         []string     `json:"childIds,omitempty"`
	BackendDOMNodeID int64        `json:"backendDOMNodeId,omitempty"`
	FrameID          string       `json:"frameId,omitempty"`
}

// GetStringValue returns string content if AXValue holds a string.
func (v *AXValue) GetStringValue() string {
	if v == nil || v.Value == nil {
		return ""
	}
	if s, ok := v.Value.(string); ok {
		return s
	}
	return ""
}

// GetFullAXTree retrieves the entire accessibility tree from the current page.
func (c *Client) GetFullAXTree(ctx context.Context, depth int, maxDepth int) ([]AXNode, error) {
	var res struct {
		Nodes []AXNode `json:"nodes"`
	}
	params := map[string]interface{}{}
	if depth > 0 {
		params["depth"] = depth
	}
	if maxDepth > 0 {
		params["max_depth"] = maxDepth
	}
	if err := c.Call(ctx, "Accessibility.getFullAXTree", params, &res); err != nil {
		return nil, err
	}
	return res.Nodes, nil
}