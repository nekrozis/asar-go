package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestExtractContinuesAfterEntryErrors(t *testing.T) {
	temp := t.TempDir()
	src := filepath.Join(temp, "app")
	archive := filepath.Join(temp, "app.asar")
	dest := filepath.Join(temp, "out")
	for _, name := range []string{"a.external", "b.txt", "c.external", "d.txt"} {
		writeTestFile(t, filepath.Join(src, name), []byte(name))
	}
	if err := run([]string{"pack", src, archive, "--unpack", "*.external"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.external", "c.external"} {
		if err := os.Remove(filepath.Join(archive+".unpacked", name)); err != nil {
			t.Fatal(err)
		}
	}

	err := run([]string{"extract", archive, dest}, io.Discard)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing-file errors, got %v", err)
	}
	for _, name := range []string{"a.external", "c.external"} {
		if !strings.Contains(err.Error(), `extract "`+name+`"`) {
			t.Errorf("missing error for %q: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Errorf("failed entry %q was written: %v", name, err)
		}
	}
	for _, name := range []string{"b.txt", "d.txt"} {
		assertContent(t, filepath.Join(dest, name), []byte(name))
	}
}

func TestListBuffersOutputAndHandlesFlushErrors(t *testing.T) {
	temp := t.TempDir()
	src := filepath.Join(temp, "app")
	archive := filepath.Join(temp, "app.asar")
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		writeTestFile(t, filepath.Join(src, name), nil)
	}
	if err := run([]string{"pack", src, archive}, io.Discard); err != nil {
		t.Fatal(err)
	}

	args := []string{"list", archive}
	var out listWriter
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	want := filepath.FromSlash("/a.txt\n/b.txt\n/c.txt\n")
	if out.writes != 1 || out.String() != want {
		t.Fatalf("list made %d writes with %q, want one write with %q", out.writes, out.String(), want)
	}
	sinkErr := errors.New("output write failed")
	if err := run(args, &listWriter{err: sinkErr}); !errors.Is(err, sinkErr) {
		t.Fatalf("expected flush failure, got %v", err)
	}
}

type listWriter struct {
	bytes.Buffer
	writes int
	err    error
}

func (w *listWriter) Write(data []byte) (int, error) {
	w.writes++
	if w.err != nil {
		return 0, w.err
	}
	return w.Buffer.Write(data)
}

func TestUpstreamInterop(t *testing.T) {
	oracle := os.Getenv("ASAR_ORACLE")
	if oracle == "" {
		t.Skip("set ASAR_ORACLE to @electron/asar@4.3.4's bin/asar.mjs")
	}
	temp := t.TempDir()
	t.Chdir(temp)
	upstream := func(args ...string) []byte {
		return runUpstream(t, oracle, args...)
	}
	ours := func(args ...string) []byte {
		return runTestCLI(t, args...)
	}
	if got := string(upstream("--version")); strings.TrimSpace(got) != "v4.3.4" {
		t.Fatalf("unexpected oracle version: %q", got)
	}
	files := map[string][]byte{
		".hidden":             []byte("do not pack"),
		".settings/ignore.js": []byte("do not pack"),
		"app.js":              []byte("console.log('ASAR')"),
		"copy.js":             []byte("console.log('ASAR')"),
		"2":                   []byte("numeric name"),
		"10":                  []byte("another numeric name"),
		"empty":               {},
		"native/addon.node":   []byte("native"),
		"nested/assets/路.txt": []byte("资源"),
		"nested/cache/a.bin":  bytes.Repeat([]byte{42}, 4<<20+3),
		"nested/run.sh":       []byte("echo ok"),
	}
	for name, data := range files {
		writeTestFile(t, filepath.Join("app", name), data)
	}
	if err := os.MkdirAll("app/empty-dir", 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "ordering.txt", []byte("trace: nested/run.sh\n/app.js\n"))
	args := []string{"--unpack-dir", "**/{assets,cache}", "--unpack", "*.node", "--exclude-hidden", "--ordering=ordering.txt"}
	upstream(append([]string{"p", "app", "node.asar"}, args...)...)
	ours(append([]string{"p", "app", "go.asar"}, args...)...)
	for _, archive := range []string{"node.asar", "go.asar"} {
		got := ours("l", archive, "-i")
		if want := upstream("l", archive, "-i"); !bytes.Equal(got, want) {
			t.Fatalf("list %s:\nGo:\n%s\nupstream:\n%s", archive, got, want)
		}
	}
	if got, want := ours("l", "go.asar", "-i"), upstream("l", "node.asar", "-i"); !bytes.Equal(got, want) {
		t.Fatalf("packed lists differ:\nGo:\n%s\nupstream:\n%s", got, want)
	}
	ours("e", "node.asar", "go-out", "--verify")
	upstream("e", "go.asar", "node-out")
	ours("ef", "node.asar", "nested/assets/路.txt", "--verify")
	assertContent(t, "路.txt", files["nested/assets/路.txt"])
	for _, out := range []string{"go-out", "node-out"} {
		for name, data := range files {
			extracted := filepath.Join(out, name)
			if strings.HasPrefix(name, ".") {
				if _, err := os.Stat(extracted); !os.IsNotExist(err) {
					t.Fatalf("%s should be absent, got %v", extracted, err)
				}
				continue
			}
			assertContent(t, extracted, data)
		}
		if info, err := os.Stat(filepath.Join(out, "empty-dir")); err != nil || !info.IsDir() {
			t.Fatalf("empty directory was not restored: %v", err)
		}
	}
	for _, archive := range []string{"node.asar", "go.asar"} {
		for _, name := range []string{"native/addon.node", "nested/assets/路.txt", "nested/cache/a.bin"} {
			assertContent(t, filepath.Join(archive+".unpacked", name), files[name])
		}
	}
	// Compare file metadata independently of JSON field ordering.
	script := `
import { pathToFileURL } from 'node:url';
import { resolve } from 'node:path';
const { getRawHeader } = await import(pathToFileURL(resolve(process.argv[1], '../../lib/asar.js')));
const left = getRawHeader('node.asar').header;
const right = getRawHeader('go.asar').header;
const { isDeepStrictEqual } = await import('node:util');
if (!isDeepStrictEqual(left, right)) {
  console.error(JSON.stringify({ left, right }, null, 2));
  process.exit(1);
}`
	cmd := exec.Command("node", "--input-type=module", "-e", script, oracle)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("archive metadata differs: %v\n%s", err, out)
	}
	t.Run("symlinks", func(t *testing.T) {
		testUpstreamSymlinks(t, oracle)
	})
}

func testUpstreamSymlinks(t *testing.T, oracle string) {
	t.Helper()
	t.Chdir(t.TempDir())
	data := []byte("linked content")
	writeTestFile(t, "app/docs/readme.txt", data)
	if err := os.MkdirAll("app/nested", 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"app/nested/alias.txt": "../docs/readme.txt",
		"app/dir-link":         "docs",
	} {
		if err := os.Symlink(filepath.FromSlash(target), filepath.FromSlash(name)); err != nil {
			const privilegeNotHeld = syscall.Errno(1314)
			if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, privilegeNotHeld)) {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			t.Fatal(err)
		}
	}
	runUpstream(t, oracle, "pack", "app", "node.asar")
	runTestCLI(t, "pack", "app", "go.asar")

	goList := runTestCLI(t, "list", "go.asar")
	nodeList := runUpstream(t, oracle, "list", "node.asar")
	if !bytes.Equal(goList, nodeList) {
		t.Fatalf("packed link lists differ:\nGo:\n%s\nupstream:\n%s", goList, nodeList)
	}
	runTestCLI(t, "extract", "node.asar", "go-out", "--verify")
	runUpstream(t, oracle, "extract", "go.asar", "node-out")
	for _, output := range []string{"go-out", "node-out"} {
		alias := filepath.Join(output, "nested", "alias.txt")
		assertContent(t, alias, data)
		if runtime.GOOS == "windows" {
			continue
		}
		assertLink(t, alias, "../docs/readme.txt")
		assertLink(t, filepath.Join(output, "dir-link"), "docs")
		assertContent(t, filepath.Join(output, "dir-link", "readme.txt"), data)
	}
	for _, path := range []string{"dir-link/readme.txt", "nested/alias.txt"} {
		path = filepath.FromSlash(path)
		runTestCLI(t, "extract-file", "node.asar", path, "--verify")
		assertContent(t, filepath.Base(path), data)
		if err := os.Remove(filepath.Base(path)); err != nil {
			t.Fatal(err)
		}
		runUpstream(t, oracle, "extract-file", "go.asar", path)
		assertContent(t, filepath.Base(path), data)
	}
}

func assertLink(t *testing.T, name, want string) {
	t.Helper()
	got, err := os.Readlink(name)
	if err != nil || filepath.ToSlash(got) != want {
		t.Fatalf("link %q points to %q, %v; want %q", name, got, err, want)
	}
}

func runUpstream(t *testing.T, oracle string, args ...string) []byte {
	t.Helper()
	result, err := exec.Command("node", append([]string{oracle}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("upstream %v: %v\n%s", args, err, result)
	}
	return normalLines(result)
}

func runTestCLI(t *testing.T, args ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Fatalf("Go CLI %v: %v", args, err)
	}
	return normalLines(out.Bytes())
}

func normalLines(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

func writeTestFile(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertContent(t *testing.T, name string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s content hash is %x, want %x", name, sha256.Sum256(got), sha256.Sum256(want))
	}
}
