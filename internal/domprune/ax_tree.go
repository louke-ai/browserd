package domprune

import (
	"browserd/internal/cdp"
)

// PrunedNode represents an interactive or high-value semantic element pruned from the AXTree.
type PrunedNode struct {
	RefIndex      int             `json:"ref_index"`
	Role          string          `json:"role"`
	Name          string          `json:"name,omitempty"`
	Value         string          `json:"value,omitempty"`
	Description   string          `json:"description,omitempty"`
	BackendNodeID int64           `json:"backend_node_id"`
	BoundingBox   cdp.BoundingBox `json:"bounding_box,omitempty"`
	Checked       string          `json:"checked,omitempty"`  // "true", "false", "mixed"
	Selected      bool            `json:"selected,omitempty"`
	Expanded      string          `json:"expanded,omitempty"` // "true", "false"
	Required      bool            `json:"required,omitempty"`
	Invalid       bool            `json:"invalid,omitempty"`
	Disabled      bool            `json:"disabled,omitempty"`
	Focused       bool            `json:"focused,omitempty"`
}