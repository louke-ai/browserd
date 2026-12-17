package runtimepaths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRequiresRoot(t *testing.T) {
	if _, err := Resolve(" "); err != ErrRootRequired {
		t.Fatalf("Resolve empty root error = %v, want %v", err, ErrRootRequired)
	}
}

func TestResolveUsesCurrentDirectoryForRelativeRoot(t *testing.T) {
	workingDir := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workingDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })

	resolvedWorkingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	paths, err := Resolve(filepath.Join("runtime", "louke"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(resolvedWorkingDir, "runtime", "louke"); paths.Root != want {
		t.Fatalf("Root = %q, want %q", paths.Root, want)
	}
	if want := filepath.Join(paths.Root, "state"); paths.State != want {
		t.Fatalf("State = %q, want %q", paths.State, want)
	}
	if want := filepath.Join(paths.Root, "run"); paths.Run != want {
		t.Fatalf("Run = %q, want %q", paths.Run, want)
	}
}

func TestEnsureCreatesAllDirectories(t *testing.T) {
	paths, err := Resolve(filepath.Join(t.TempDir(), "nested", "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{paths.State, paths.Run, paths.Logs, paths.Cache, paths.Tmp, paths.Artifacts} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat(%q): %v", dir, err)
		}
		if !info.IsDir() {
			t.Errorf("%q is not a directory", dir)
		}
	}
}
