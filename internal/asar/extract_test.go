package asar

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestWriteRegularCleansUpAfterRenameFailure(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "existing")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "keep"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := writeRegular(root, "existing", strings.NewReader("new"), 3, false, nil); err == nil {
		t.Fatal("expected replacing a directory with a regular file to fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "existing" {
		t.Fatalf("unexpected output entries: %v, %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "keep"))
	if err != nil || string(data) != "original" {
		t.Fatalf("existing content = %q, %v; want original", data, err)
	}
}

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
	for _, err := range []error{a.Extract(dest, ExtractOptions{}), a.ExtractFile("external", dest, ExtractOptions{})} {
		if err == nil || !strings.Contains(err.Error(), "must be a real directory") {
			t.Fatalf("expected sidecar directory error, got %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "external")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected sidecar output: %v", err)
	}
}

func TestVerifyDoesNotPublishCorruptFiles(t *testing.T) {
	temp := t.TempDir()
	src, dest := filepath.Join(temp, "src"), filepath.Join(temp, "dest")
	for _, dir := range []string{src, dest} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"0-packed", "1-external", "2-good"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(temp, "app.asar")
	if _, err := Pack(src, name, PackOptions{Unpack: "1-external"}); err != nil {
		t.Fatal(err)
	}
	a, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	offset, err := a.packedOffset(a.files.entries["0-packed"])
	if err := errors.Join(err, a.Close()); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteAt([]byte("X"), offset)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(name+".unpacked", "1-external"), []byte("X-external"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "0-packed"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err = Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	opts := ExtractOptions{Verify: true}
	err = a.Extract(dest, opts)
	if err == nil || !strings.Contains(err.Error(), `"0-packed": SHA-256 mismatch`) ||
		!strings.Contains(err.Error(), `"1-external": SHA-256 mismatch`) {
		t.Fatalf("unexpected integrity errors: %v", err)
	}
	for filename, want := range map[string]string{"0-packed": "keep me", "2-good": "2-good"} {
		got, err := os.ReadFile(filepath.Join(dest, filename))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", filename, got, err, want)
		}
	}
	if err := a.ExtractFile("1-external", dest, opts); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected an unpacked hash mismatch: %v", err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected files left in the destination: %v, %v", entries, err)
	}
}

func makeTestSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		const privilegeNotHeld = syscall.Errno(1314)
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, privilegeNotHeld)) {
			t.Skipf("symbolic links unavailable: %v", err)
		}
		t.Fatal(err)
	}
}
