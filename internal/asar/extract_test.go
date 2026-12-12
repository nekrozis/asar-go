package asar

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteLinkKeepsRelativeParentComponents(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeTestSymlink(t, "target", filepath.Join(dir, "probe"))
	if err := writeLink(root, "nested/link", "target"); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dir, "nested", "link"))
	if err != nil || filepath.ToSlash(target) != "../target" {
		t.Fatalf("link target = %q, %v", target, err)
	}
}

func TestWriteLinkRejectsRedirectedPaths(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		redirect   string
		redirectTo string
		target     string
		link       string
	}{
		{"parent", "nested", ".", "target", "nested/link"},
		{"target", "target", "..", "target", "link"},
		{"target ancestor", "redirect", "..", "redirect/missing", "link"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			makeTestSymlink(t, scenario.redirectTo, filepath.Join(dir, scenario.redirect))
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := writeLink(root, scenario.link, scenario.target); err == nil {
				t.Fatal("published a link through a redirected path")
			}
			for _, name := range []string{scenario.link, "link"} {
				if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected link output %q: %v", name, err)
				}
			}
		})
	}
}

func TestExtractRejectsSidecarRootSymlink(t *testing.T) {
	temp := t.TempDir()
	src, dest := filepath.Join(temp, "src"), filepath.Join(temp, "dest")
	for _, dir := range []string{src, dest} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "external"), []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(temp, "app.asar")
	if _, err := Pack(src, archive, PackOptions{Unpack: "external"}); err != nil {
		t.Fatal(err)
	}
	sidecar := archive + ".unpacked"
	if err := os.Rename(sidecar, filepath.Join(temp, "displaced")); err != nil {
		t.Fatal(err)
	}
	makeTestSymlink(t, filepath.Join(temp, "displaced"), sidecar)
	a, err := Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, err := range []error{a.Extract(dest), a.ExtractFile("external", dest)} {
		if err == nil || !strings.Contains(err.Error(), "must be a real directory") {
			t.Fatalf("expected sidecar directory error, got %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "external")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected sidecar output: %v", err)
	}
}

func makeTestSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission) {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		t.Fatal(err)
	}
}
