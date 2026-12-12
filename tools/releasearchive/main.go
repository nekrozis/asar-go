package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type member struct {
	name string
	mode os.FileMode
	data []byte
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 3 || (args[2] != "asar" && args[2] != "asar.exe") {
		return errors.New("usage: releasearchive <staging-dir> <output> <asar|asar.exe>")
	}
	epoch, err := strconv.ParseInt(os.Getenv("SOURCE_DATE_EPOCH"), 10, 64)
	if err != nil || epoch < 0 {
		return errors.New("SOURCE_DATE_EPOCH must be a non-negative Unix timestamp")
	}
	stamp := time.Unix(epoch, 0).UTC()
	output := args[1]
	var write func(io.Writer, []member, time.Time) error
	switch {
	case strings.HasSuffix(output, ".zip"):
		write = writeZIP
	case strings.HasSuffix(output, ".tar.gz"):
		write = writeTarGzip
	default:
		return fmt.Errorf("unsupported archive format: %q", output)
	}

	names := []string{"LICENSE", "README.md", "THIRD_PARTY_NOTICES.txt", args[2]}
	sort.Strings(names)
	var files []member
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(args[0], name))
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if name == args[2] {
			mode = 0o755
		}
		files = append(files, member{name, mode, data})
	}
	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	err = errors.Join(write(out, files, stamp), out.Close())
	if err != nil {
		os.Remove(output)
	}
	return err
}

func writeZIP(out io.Writer, files []member, stamp time.Time) (err error) {
	zipFloor := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	if stamp.Before(zipFloor) {
		stamp = zipFloor
	}
	w := zip.NewWriter(out)
	defer func() { err = errors.Join(err, w.Close()) }()
	for _, file := range files {
		header := &zip.FileHeader{Name: file.name, Method: zip.Deflate, Modified: stamp}
		header.SetMode(file.mode)
		dst, err := w.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := dst.Write(file.data); err != nil {
			return err
		}
	}
	return nil
}

func writeTarGzip(out io.Writer, files []member, stamp time.Time) (err error) {
	gz := gzip.NewWriter(out)
	gz.ModTime = stamp
	tarWriter := tar.NewWriter(gz)
	defer func() { err = errors.Join(err, tarWriter.Close(), gz.Close()) }()
	for _, file := range files {
		header := &tar.Header{
			Name: file.name, Mode: int64(file.mode), Size: int64(len(file.data)),
			ModTime: stamp, Format: tar.FormatUSTAR,
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}
		if _, err := tarWriter.Write(file.data); err != nil {
			return err
		}
	}
	return nil
}
