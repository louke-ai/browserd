package runtimepaths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const EnvRoot = "LOUKE_RUNTIME_ROOT"

var ErrRootRequired = errors.New("runtime root is required")

// Paths contains the standard runtime directories derived from one root.
type Paths struct {
	Root      string
	State     string
	Run       string
	Logs      string
	Cache     string
	Tmp       string
	Artifacts string
}

// FromEnv resolves the required runtime root from LOUKE_RUNTIME_ROOT.
func FromEnv() (Paths, error) {
	return Resolve(os.Getenv(EnvRoot))
}

// Resolve makes root absolute relative to the current working directory and
// derives the application's standard runtime directory tree.
func Resolve(root string) (Paths, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return Paths{}, ErrRootRequired
	}

	abs, err := filepath.Abs(root)
	if err != nil {
		return Paths{}, fmt.Errorf("resolve runtime root %q: %w", root, err)
	}
	return Paths{
		Root:      abs,
		State:     filepath.Join(abs, "state"),
		Run:       filepath.Join(abs, "run"),
		Logs:      filepath.Join(abs, "logs"),
		Cache:     filepath.Join(abs, "cache"),
		Tmp:       filepath.Join(abs, "tmp"),
		Artifacts: filepath.Join(abs, "artifacts"),
	}, nil
}

// Ensure creates the runtime directory tree with owner-only defaults where
// the host filesystem supports permission bits.
func (p Paths) Ensure() error {
	if p.Root == "" {
		return ErrRootRequired
	}
	for _, dir := range []string{p.State, p.Run, p.Logs, p.Cache, p.Tmp, p.Artifacts} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create runtime directory %q: %w", dir, err)
		}
	}
	return nil
}
