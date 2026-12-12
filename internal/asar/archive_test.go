package asar

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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

func TestListAndExtractWithUnusableEntries(t *testing.T) {
	size := int64(3)
	root := newDirectory()
	root.entries["truncated"] = &entry{Size: &size, Offset: "3"}
	root.entries["link"] = &entry{Link: "../missing"}
	root.entries["intact"] = &entry{Size: &size, Offset: "0"}
	root.names = []string{"truncated", "link", "intact"}
	header, err := encodeHeader(root)
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	name := filepath.Join(temp, "truncated.asar")
	if err := os.WriteFile(name, append(header, "abcx"...), 0o644); err != nil {
		t.Fatal(err)
	}
	archive, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	var listing bytes.Buffer
	if err := archive.List(&listing, false); err != nil {
		t.Fatal(err)
	}
	if want := filepath.FromSlash("/truncated\n/link\n/intact\n"); listing.String() != want {
		t.Fatalf("list = %q; want %q", listing.String(), want)
	}
	opts := ExtractOptions{}
	for _, tc := range []struct{ entry, want string }{
		{"truncated", "file range"},
		{"link", "invalid archive path"},
	} {
		if err := archive.ExtractFile(tc.entry, temp, opts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("extract-file %q: got %v; want %q", tc.entry, err, tc.want)
		}
		if _, err := os.Lstat(filepath.Join(temp, tc.entry)); !os.IsNotExist(err) {
			t.Errorf("unexpected output for %q: %v", tc.entry, err)
		}
	}
	if err := archive.ExtractFile("intact", temp, opts); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(temp, "out")
	err = archive.Extract(out, opts)
	if err == nil || !strings.Contains(err.Error(), "file range") || !strings.Contains(err.Error(), "invalid archive path") {
		t.Fatalf("expected both extraction errors, got %v", err)
	}
	for _, dir := range []string{temp, out} {
		data, err := os.ReadFile(filepath.Join(dir, "intact"))
		if err != nil || string(data) != "abc" {
			t.Errorf("%s: intact file = %q, %v; want abc", dir, data, err)
		}
	}
	if entries, err := os.ReadDir(out); err != nil || len(entries) != 1 || entries[0].Name() != "intact" {
		t.Fatalf("unexpected files in output: %v, %v", entries, err)
	}
}

func TestListQuotesPathsWithControlCharacters(t *testing.T) {
	files := newDirectory()
	names := []string{"路面 data.txt", "line\nbreak", "escape\x1b", "control\u009b", "bidi\u202e", "separator\u2028"}
	for _, name := range names {
		files.entries[name] = &entry{}
		files.names = append(files.names, name)
	}
	files.entries["line\nbreak"].Unpacked = true
	archive := &Archive{files: files}
	var output bytes.Buffer
	if err := archive.List(&output, true); err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	for i, name := range names {
		display := filepath.FromSlash("/" + name)
		if i != 0 {
			display = strconv.Quote(display)
		}
		prefix := "pack   : "
		if name == "line\nbreak" {
			prefix = "unpack : "
		}
		fmt.Fprintln(&want, prefix+display)
	}
	if output.String() != want.String() {
		t.Fatalf("list = %q; want %q", output.String(), want.String())
	}
}

func TestPackRejectsReplacingSidecarOfTruncatedArchive(t *testing.T) {
	temp := t.TempDir()
	src := filepath.Join(temp, "input")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"external", "packed"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(temp, "app.asar")
	opts := PackOptions{Unpack: "external"}
	if _, err := Pack(src, name, opts); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	old = old[:len(old)-1]
	if err := os.WriteFile(name, old, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Pack(src, name, opts); err == nil || !strings.Contains(err.Error(), "file range") {
		t.Fatalf("expected previous archive validation error, got %v", err)
	}
	data, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(data, old) {
		t.Fatalf("previous archive changed: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(name+".unpacked", "external"))
	if err != nil || string(data) != "external" {
		t.Fatalf("previous sidecar changed: %q, %v", data, err)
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
