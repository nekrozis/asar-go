package asar

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

const integrityBlock = 4 << 20

type integrity struct {
	Algorithm string   `json:"algorithm"`
	Hash      string   `json:"hash"`
	BlockSize int      `json:"blockSize"`
	Blocks    []string `json:"blocks"`
}

type PackOptions struct {
	Unpack        string
	UnpackDir     string
	Ordering      string
	ExcludeHidden bool
}

type sourceEntry struct {
	name string
	node *entry
}

// Pack returns the ordering file's coverage, when an ordering file was supplied.
func Pack(src, dest string, options PackOptions) (float64, error) {
	sourceRoot, err := filepath.EvalSymlinks(src)
	if err != nil {
		return 0, err
	}
	sourceRoot, err = filepath.Abs(sourceRoot)
	if err != nil {
		return 0, err
	}
	input, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return 0, err
	}
	defer input.Close()
	header, entries, err := inventory(input, filepath.Clean(src), options)
	if err != nil {
		return 0, err
	}
	coverage, err := orderEntries(entries, options.Ordering)
	if err != nil {
		return 0, err
	}
	recordOrder(header, entries)
	dest, err = filepath.Abs(dest)
	if err != nil {
		return 0, err
	}
	if relative, err := filepath.Rel(sourceRoot, dest); err == nil && filepath.IsLocal(relative) {
		return 0, errors.New("archive output must be outside the source directory")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dest))
	if err != nil {
		return 0, err
	}
	if relative, err := filepath.Rel(sourceRoot, parent); err == nil && filepath.IsLocal(relative) {
		return 0, errors.New("archive output must be outside the source directory")
	}
	dest = filepath.Join(parent, filepath.Base(dest))
	stage, err := os.MkdirTemp(parent, ".asar-pack-")
	if err != nil {
		return 0, err
	}
	keepStage := false
	defer func() {
		if !keepStage {
			os.RemoveAll(stage)
		}
	}()
	if err := stageArchive(input, stage, header, entries); err != nil {
		return 0, err
	}
	keepStage, err = publishArchive(stage, dest)
	return coverage, err
}

func inventory(input *os.Root, src string, options PackOptions) (*directory, []sourceEntry, error) {
	for _, pattern := range []string{options.Unpack, options.UnpackDir} {
		if err := validatePattern(pattern); err != nil {
			return nil, nil, err
		}
	}
	root := newDirectory()
	dirs := map[string]*entry{".": {Files: root}}
	var entries []sourceEntry
	err := fs.WalkDir(input.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		base := path.Base(name)
		if !validName(base) {
			return fmt.Errorf("invalid entry name %q", base)
		}
		if options.ExcludeHidden && strings.HasPrefix(base, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		parent := dirs[path.Dir(name)]
		e := &entry{Unpacked: parent.Unpacked}
		matchDir := name
		if d.Type().IsRegular() && !d.IsDir() {
			matchDir = path.Dir(name)
			if matchDir == "." {
				matchDir = ""
			}
		}
		e.Unpacked = e.Unpacked || options.UnpackDir != "" &&
			(strings.HasPrefix(matchDir, filepath.ToSlash(options.UnpackDir)) || match(options.UnpackDir, matchDir))
		switch {
		case d.IsDir():
			e.Files = newDirectory()
			dirs[name] = e
		case d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0:
			if options.Unpack != "" {
				candidate := filepath.ToSlash(filepath.Join(src, filepath.FromSlash(name)))
				if !strings.Contains(filepath.ToSlash(options.Unpack), "/") {
					candidate = base
				}
				e.Unpacked = e.Unpacked || match(options.Unpack, candidate)
			}
			if d.Type()&fs.ModeSymlink != 0 {
				e.Link, err = readLink(input, name)
				if err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unsupported file type at %q", name)
		}
		parent.Files.entries[base] = e
		entries = append(entries, sourceEntry{name, e})
		return nil
	})
	slices.SortFunc(entries, func(a, b sourceEntry) int { return strings.Compare(a.name, b.name) })
	return root, entries, err
}

func readLink(root *os.Root, name string) (string, error) {
	local := filepath.FromSlash(name)
	target, err := root.Readlink(local)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(root.Name(), filepath.Dir(local), target)
	}
	relative, err := filepath.Rel(root.Name(), target)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("%q links outside the source directory", name)
	}
	return filepath.ToSlash(relative), nil
}

func validatePattern(pattern string) error {
	for _, operator := range []string{"!(", "?(", "+(", "*(", "@("} {
		if strings.Contains(pattern, operator) {
			return fmt.Errorf("unsupported extglob %q", pattern)
		}
	}
	if !doublestar.ValidatePattern(filepath.ToSlash(strings.TrimLeft(pattern, "!"))) {
		return fmt.Errorf("invalid glob %q", pattern)
	}
	return nil
}

func match(pattern, name string) bool {
	pattern = filepath.ToSlash(pattern)
	plain := strings.TrimLeft(pattern, "!")
	if strings.HasPrefix(plain, "#") && plain == pattern {
		return false
	}
	matched := doublestar.MatchUnvalidated(plain, name)
	return matched != ((len(pattern)-len(plain))%2 == 1)
}

func orderEntries(entries []sourceEntry, ordering string) (float64, error) {
	if ordering == "" {
		return 0, nil
	}
	data, err := os.ReadFile(ordering)
	if err != nil {
		return 0, err
	}
	known := make(map[string]bool, len(entries))
	for _, entry := range entries {
		known[entry.name] = true
	}
	priorities := make(map[string]int)
	for line := range strings.SplitSeq(string(data), "\n") {
		if colon := strings.LastIndexByte(line, ':'); colon >= 0 {
			line = line[colon+1:]
		}
		name := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(line), "\\", "/"), "/")
		var route []string
		for ; name != "." && name != ""; name = path.Dir(name) {
			route = append(route, name)
		}
		for i := len(route) - 1; i >= 0; i-- {
			name := route[i]
			if known[name] && priorities[name] == 0 {
				priorities[name] = len(priorities) + 1
			}
		}
	}
	slices.SortStableFunc(entries, func(a, b sourceEntry) int {
		aRank, bRank := priorities[a.name], priorities[b.name]
		if aRank == 0 {
			aRank = len(entries) + 1
		}
		if bRank == 0 {
			bRank = len(entries) + 1
		}
		return aRank - bRank
	})
	return 100 * float64(len(priorities)) / float64(len(entries)), nil
}

func recordOrder(root *directory, entries []sourceEntry) {
	dirs := make(map[string]*directory)
	dirs["."] = root
	for _, item := range entries {
		if item.node.Files != nil {
			dirs[item.name] = item.node.Files
		}
	}
	for _, item := range entries {
		dir := dirs[path.Dir(item.name)]
		dir.names = append(dir.names, path.Base(item.name))
	}
}

func stageArchive(input *os.Root, stage string, header *directory, entries []sourceEntry) error {
	payload, err := os.Create(filepath.Join(stage, "payload"))
	if err != nil {
		return err
	}
	defer payload.Close()
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	buffer := make([]byte, integrityBlock)
	seen := make(map[string]int64)
	var next int64
	for _, item := range entries {
		e := item.node
		switch {
		case e.Files != nil:
			continue
		case e.Link != "":
			if e.Unpacked {
				if err := writeLink(root, path.Join("unpacked", item.name), path.Join("unpacked", e.Link)); err != nil {
					return fmt.Errorf("stage link %q: %w", item.name, err)
				}
			}
			continue
		}
		err := stageFile(input, root, item, payload, buffer)
		if err != nil {
			return fmt.Errorf("pack %q: %w", item.name, err)
		}
		if e.Unpacked {
			continue
		}
		offset, duplicate := seen[e.Integrity.Hash]
		if duplicate {
			if err := payload.Truncate(next); err != nil {
				return err
			}
			if _, err := payload.Seek(next, io.SeekStart); err != nil {
				return err
			}
		} else {
			offset = next
			seen[e.Integrity.Hash] = offset
			next += *e.Size
		}
		e.Offset = strconv.FormatInt(offset, 10)
	}
	data, err := encodeHeader(header)
	if err != nil {
		return err
	}
	archive, err := os.OpenFile(filepath.Join(stage, "archive"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = archive.Write(data)
	if err == nil {
		_, err = payload.Seek(0, io.SeekStart)
	}
	if err == nil {
		_, err = io.Copy(archive, payload)
	}
	return errors.Join(err, archive.Close())
}

func stageFile(input, stage *os.Root, item sourceEntry, payload *os.File, buffer []byte) error {
	file, err := input.Open(filepath.FromSlash(item.name))
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source entry is no longer a regular file")
	}
	e := item.node
	e.Executable = runtime.GOOS != "windows" && info.Mode()&0o100 != 0
	var out io.Writer = payload
	var external *os.File
	if e.Unpacked {
		name := filepath.FromSlash(path.Join("unpacked", item.name))
		if err := stage.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		external, err = stage.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		out = external
	}
	sum, size, err := copyIntegrity(out, file, buffer)
	if external != nil {
		err = errors.Join(err, external.Close())
	}
	e.Size, e.Integrity = &size, sum
	return err
}

func copyIntegrity(out io.Writer, in io.Reader, buffer []byte) (*integrity, int64, error) {
	hash := sha256.New()
	result := &integrity{Algorithm: "SHA256", BlockSize: integrityBlock}
	var size int64
	for {
		n, err := io.ReadFull(in, buffer)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return nil, 0, err
		}
		block := buffer[:n]
		if n > 0 || size == 0 {
			digest := sha256.Sum256(block)
			result.Blocks = append(result.Blocks, hex.EncodeToString(digest[:]))
			hash.Write(block)
			if _, err := out.Write(block); err != nil {
				return nil, 0, err
			}
			size += int64(n)
		}
		if err != nil {
			result.Hash = hex.EncodeToString(hash.Sum(nil))
			return result, size, nil
		}
	}
}

// Stage both outputs on the destination volume. Restore the old sidecar if the
// final archive rename fails.
func publishArchive(stage, dest string) (keepStage bool, err error) {
	lockName := dest + ".lock"
	lock, err := os.OpenFile(lockName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, fmt.Errorf("lock archive output: %w", err)
	}
	defer os.Remove(lockName)
	if err := lock.Close(); err != nil {
		return false, err
	}
	sidecar := dest + ".unpacked"
	stagedSidecar := filepath.Join(stage, "unpacked")
	backup := filepath.Join(stage, "previous-unpacked")
	old, err := os.Lstat(sidecar)
	hasOld := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if hasOld {
		archive, err := os.Lstat(dest)
		if err != nil || !archive.Mode().IsRegular() || !old.IsDir() {
			return false, fmt.Errorf("refusing to replace existing sidecar %q without a regular archive and sidecar directory", sidecar)
		}
		previous, err := Open(dest)
		if err != nil {
			return false, fmt.Errorf("read previous archive before replacing its sidecar: %w", err)
		}
		if err := errors.Join(previous.checkPayloadReferences(), previous.Close()); err != nil {
			return false, fmt.Errorf("check previous archive before replacing its sidecar: %w", err)
		}
		if err := os.Rename(sidecar, backup); err != nil {
			return false, err
		}
	}
	_, err = os.Stat(stagedSidecar)
	hasNew := err == nil
	if hasNew {
		err = os.Rename(stagedSidecar, sidecar)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err == nil {
		err = os.Rename(filepath.Join(stage, "archive"), dest)
		if err == nil {
			return false, nil
		}
		if hasNew {
			if moveErr := os.Rename(sidecar, stagedSidecar); moveErr != nil {
				return true, errors.Join(err, fmt.Errorf("recovery files at %q: %w", stage, moveErr))
			}
		}
	}
	if hasOld {
		if moveErr := os.Rename(backup, sidecar); moveErr != nil {
			return true, errors.Join(err, fmt.Errorf("recovery files at %q: %w", stage, moveErr))
		}
	}
	return false, err
}
