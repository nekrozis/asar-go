package asar

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

type ExtractOptions struct {
	Verify bool
}

func (a *Archive) ExtractFile(name, dest string, opts ExtractOptions) error {
	name, err := archivePath(strings.TrimLeft(name, "/\\"))
	if err != nil {
		return err
	}
	resolved, e, err := a.resolve(name)
	if err != nil {
		return err
	}
	if e.Files != nil {
		return fmt.Errorf("%q is a directory", name)
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := a.extractRegular(root, path.Base(name), resolved, e, opts); err != nil {
		return fmt.Errorf("extract %q: %w", name, err)
	}
	return nil
}

func (a *Archive) Extract(dest string, opts ExtractOptions) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	var failures []error
	if err := walk(a.files, "", func(name string, e *entry) error {
		if err := a.extractEntry(root, name, e, opts); err != nil {
			failures = append(failures, fmt.Errorf("extract %q: %w", name, err))
		}
		return nil
	}); err != nil {
		return err
	}
	return errors.Join(failures...)
}

func (a *Archive) extractEntry(root *os.Root, name string, e *entry, opts ExtractOptions) error {
	if e.Files != nil {
		local, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		return root.MkdirAll(local, 0o755)
	}
	if e.Link == "" {
		return a.extractRegular(root, name, name, e, opts)
	}
	if runtime.GOOS == "windows" {
		resolved, target, err := a.resolve(name)
		if err != nil {
			return err
		}
		if target.Files != nil {
			return root.MkdirAll(filepath.FromSlash(name), 0o755)
		}
		return a.extractRegular(root, name, resolved, target, opts)
	}
	target, err := archivePath(e.Link)
	if err != nil {
		return err
	}
	return writeLink(root, name, target)
}

func writeLink(root *os.Root, name, target string) error {
	localName, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	localTarget, err := filepath.Localize(target)
	if err != nil {
		return err
	}
	parentPath := filepath.Dir(localName)
	relative, err := filepath.Rel(parentPath, localTarget)
	if err != nil {
		return err
	}
	parent, err := openLinkParent(root, parentPath)
	if err != nil {
		return err
	}
	defer parent.Close()
	// The target may be extracted later. Stat through the original root so
	// any existing redirects must still resolve within it.
	if _, err := root.Stat(localTarget); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check symbolic link target %q: %w", target, err)
	}
	temporary := ".asar-" + rand.Text()
	if err := parent.Symlink(relative, temporary); err != nil {
		return err
	}
	if err := root.Rename(filepath.Join(parentPath, temporary), localName); err != nil {
		parent.Remove(temporary)
		return err
	}
	return nil
}

// Relative targets are computed from the archive path. The link must be
// installed at that actual depth, so its parents cannot be symlinks.
func openLinkParent(root *os.Root, name string) (*os.Root, error) {
	parent, err := root.OpenRoot(".")
	if err != nil || name == "." {
		return parent, err
	}
	for component := range strings.SplitSeq(name, string(filepath.Separator)) {
		if err := parent.Mkdir(component, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			parent.Close()
			return nil, err
		}
		child, err := openRealDirectory(parent, component)
		parent.Close()
		if err != nil {
			return nil, fmt.Errorf("open symbolic link parent %q: %w", name, err)
		}
		parent = child
	}
	return parent, nil
}

func openRealDirectory(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%q must be a real directory", name)
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil {
		child.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		child.Close()
		return nil, fmt.Errorf("directory %q changed while opening it", name)
	}
	return child, nil
}

func (a *Archive) extractRegular(root *os.Root, dest, name string, e *entry, opts ExtractOptions) error {
	var verification *integrity
	if opts.Verify {
		verification = e.Integrity
		if verification == nil {
			return errors.New("missing integrity metadata")
		}
	}
	if !e.Unpacked {
		offset, err := a.packedOffset(e)
		if err != nil {
			return err
		}
		content := io.NewSectionReader(a.file, offset, *e.Size)
		return writeRegular(root, dest, content, *e.Size, e.Executable, verification)
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	parent, err := os.OpenRoot(filepath.Dir(a.sidecar))
	if err != nil {
		return err
	}
	defer parent.Close()
	sidecar, err := openRealDirectory(parent, filepath.Base(a.sidecar))
	if err != nil {
		return fmt.Errorf("open unpacked directory: %w", err)
	}
	defer sidecar.Close()
	file, err := sidecar.Open(local)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("unpacked entry must be a regular file")
	}
	if opts.Verify && info.Size() != *e.Size {
		return fmt.Errorf("unpacked file size mismatch: got %d, want %d", info.Size(), *e.Size)
	}
	return writeRegular(root, dest, file, info.Size(), e.Executable, verification)
}

func writeRegular(root *os.Root, name string, content io.Reader, size int64, executable bool, verification *integrity) error {
	local, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	temporary := filepath.Join(filepath.Dir(local), ".asar-"+rand.Text())
	mode := os.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			root.Remove(temporary)
		}
	}()
	var copyErr error
	if verification == nil {
		_, copyErr = io.CopyN(file, content, size)
	} else {
		copyErr = verification.copyVerified(file, content, size)
	}
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	err = root.Rename(temporary, local)
	published = err == nil
	return err
}
