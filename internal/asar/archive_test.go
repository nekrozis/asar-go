package asar

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPackExtractAndReplace(t *testing.T) {
	temp := t.TempDir()
	src := filepath.Join(temp, "src")
	if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "bin", "run"), []byte("echo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("bin/run", filepath.Join(src, "run-link")); err != nil {
			t.Fatal(err)
		}
	}
	archivePath := filepath.Join(temp, "app.asar")
	_, err := Pack(src, archivePath, PackOptions{UnpackDir: "bin"})
	if err != nil {
		t.Fatal(err)
	}
	archive, err := Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	extracted := filepath.Join(temp, "out")
	if err := archive.Extract(extracted, ExtractOptions{}); err != nil {
		archive.Close()
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(extracted, "bin", "run"))
	if err != nil || string(data) != "echo" {
		t.Fatalf("extracted unpacked file: %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		target, err := os.Readlink(filepath.Join(extracted, "run-link"))
		if target != "bin/run" || err != nil {
			t.Fatalf("link: %q, %v", target, err)
		}
		info, err := os.Stat(filepath.Join(extracted, "bin", "run"))
		if err != nil || info.Mode()&0o100 == 0 {
			t.Fatalf("executable bit missing: %v, %v", info, err)
		}
	}
	if _, err := Pack(src, archivePath, PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(archivePath + ".unpacked"); !os.IsNotExist(err) {
		t.Fatalf("old sidecar should be absent: %v", err)
	}
}

func TestOpenRejectsInvalidFileRange(t *testing.T) {
	size := int64(1)
	root := newDirectory()
	root.entries["entry"] = &entry{Size: &size, Offset: "0"}
	root.names = []string{"entry"}
	header, err := encodeHeader(root)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "truncated.asar")
	if err := os.WriteFile(name, header, 0o644); err != nil {
		t.Fatal(err)
	}
	archive, err := Open(name)
	if err == nil {
		archive.Close()
		t.Fatal("opened an archive with a truncated payload")
	}
	if !strings.Contains(err.Error(), "file range") {
		t.Fatal(err)
	}
}

func TestExtractFileThroughDirectoryLink(t *testing.T) {
	size := int64(3)
	root, target := newDirectory(), newDirectory()
	root.entries["alias"] = &entry{Link: "target"}
	root.entries["target"] = &entry{Files: target}
	root.names = []string{"alias", "target"}
	target.entries["file"] = &entry{Size: &size, Offset: "0"}
	target.names = []string{"file"}
	header, err := encodeHeader(root)
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	name := filepath.Join(temp, "link.asar")
	if err := os.WriteFile(name, append(header, "abc"...), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.ExtractFile("alias/file", temp, ExtractOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := a.ExtractFile("alias/file", temp, ExtractOptions{Verify: true}); err == nil ||
		!strings.Contains(err.Error(), "missing integrity metadata") {
		t.Fatalf("expected an error for missing integrity metadata, got %v", err)
	}
	out, err := os.ReadFile(filepath.Join(temp, "file"))
	if err != nil || string(out) != "abc" {
		t.Fatalf("bad file content %q: %v", out, err)
	}
}

func TestResolveSymlinkDepth(t *testing.T) {
	for _, depth := range []int{39, 40, 41} {
		for _, throughDirectory := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d-links/directory=%t", depth, throughDirectory), func(t *testing.T) {
				files := newDirectory()
				file := &entry{}
				final := "target"
				name := "link-0"
				if throughDirectory {
					target := newDirectory()
					target.entries["file"] = file
					files.entries["target"] = &entry{Files: target}
					name += "/file"
					final += "/file"
				} else {
					files.entries["target"] = file
				}
				for i := range depth {
					target := fmt.Sprintf("link-%d", i+1)
					if i+1 == depth {
						target = "target"
					}
					files.entries[fmt.Sprintf("link-%d", i)] = &entry{Link: target}
				}
				archive := &Archive{files: files}
				got, e, err := archive.resolve(name)
				if depth > maxSymlinkDepth {
					if err == nil || !strings.Contains(err.Error(), "too many symbolic link levels") {
						t.Fatalf("expected a symlink depth error, got %v", err)
					}
				} else if err != nil || got != final || e != file {
					t.Fatalf("resolve(%q) = %q, %p, %v; want %q, %p, nil", name, got, e, err, final, file)
				}
			})
		}
	}
}

func TestIntegrityBlockBoundary(t *testing.T) {
	content := bytes.Repeat([]byte{7}, integrityBlock)
	sum, n, err := copyIntegrity(&bytes.Buffer{}, bytes.NewReader(content), make([]byte, integrityBlock))
	if err != nil || n != integrityBlock || len(sum.Blocks) != 1 || sum.Blocks[0] != sum.Hash {
		t.Fatalf("unexpected result: %v, %d, %v", sum, n, err)
	}
}
