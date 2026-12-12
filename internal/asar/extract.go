package asar

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

func (a *Archive) ExtractFile(name, dest string) error {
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
	return a.extractRegular(root, path.Base(name), resolved, e)
}

func (a *Archive) Extract(dest string) error {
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
		if err := a.extractEntry(root, name, e); err != nil {
			failures = append(failures, fmt.Errorf("extract %q: %w", name, err))
		}
		return nil
	}); err != nil {
		return err
	}
	return errors.Join(failures...)
}

func (a *Archive) extractEntry(root *os.Root, name string, e *entry) error {
	if e.Files != nil {
		local, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		return root.MkdirAll(local, 0o755)
	}
	if e.Link == "" {
		return a.extractRegular(root, name, name, e)
	}
	if runtime.GOOS == "windows" {
		resolved, target, err := a.resolve(name)
		if err != nil {
			return err
		}
		if target.Files != nil {
			return root.MkdirAll(filepath.FromSlash(name), 0o755)
		}
		return a.extractRegular(root, name, resolved, target)
	}
	return writeLink(root, name, e.Link)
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
	parent := filepath.Dir(localName)
	relative, err := filepath.Rel(parent, localTarget)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	temporary := filepath.Join(parent, ".asar-"+rand.Text())
	if err := root.Symlink(relative, temporary); err != nil {
		return err
	}
	defer root.Remove(temporary)
	return root.Rename(temporary, localName)
}

func (a *Archive) extractRegular(root *os.Root, dest, name string, e *entry) error {
	if !e.Unpacked {
		content := io.NewSectionReader(a.file, a.dataStart+e.offset, *e.Size)
		return writeRegular(root, dest, content, *e.Size, e.Executable)
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	sidecar, err := os.OpenRoot(a.sidecar)
	if err != nil {
		return err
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
	return writeRegular(root, dest, file, info.Size(), e.Executable)
}

func writeRegular(root *os.Root, name string, content io.Reader, size int64, executable bool) error {
	local, err := filepath.Localize(name)
	if err != nil {
		return err
	}
	parent := filepath.Dir(local)
	if err := root.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	temporary := filepath.Join(parent, ".asar-"+rand.Text())
	mode := os.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, copyErr := io.CopyN(file, content, size)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(temporary, local)
}
