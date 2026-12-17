package automation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// OpHandler defines a pluggable step operator in the automation engine.
type OpHandler interface {
	Name() string
	IsInteractive() bool
	Validate(raw json.RawMessage, vctx *ValidateContext) error
	Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error
}

// Registry maps step op names to OpHandler implementations.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]OpHandler
}

// NewRegistry creates an empty OpHandler registry.
func NewRegistry() *Registry {
	return &Registry{
		handlers: make(map[string]OpHandler),
	}
}

// Register adds or replaces an OpHandler by name.
func (r *Registry) Register(h OpHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[h.Name()] = h
}

// Get returns the OpHandler registered for op.
func (r *Registry) Get(op string) (OpHandler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[op]
	return h, ok
}

// Names returns all registered op names.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for k := range r.handlers {
		out = append(out, k)
	}
	return out
}

// DefaultRegistry returns a Registry populated with all built-in browser automation operators.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	registerInteractOps(r)
	registerContextOps(r)
	registerDataOps(r)
	registerControlOps(r)
	return r
}

// decodeStrict unmarshals a step's With payload rejecting any unknown/misspelled fields.
func decodeStrict(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid op parameters: %w", err)
	}
	return nil
}
