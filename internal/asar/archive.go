package asar

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const maxHeaderSize = 128 << 20
const maxSymlinkDepth = 40

type index struct {
	Files *directory `json:"files"`
}

type entry struct {
	Files      *directory `json:"files,omitempty"`
	Size       *int64     `json:"size,omitempty"`
	Offset     string     `json:"offset,omitempty"`
	Link       string     `json:"link,omitempty"`
	Unpacked   bool       `json:"unpacked,omitempty"`
	Executable bool       `json:"executable,omitempty"`
	Integrity  *integrity `json:"integrity,omitempty"`

	offset int64
}

type directory struct {
	entries map[string]*entry
	names   []string
}

func newDirectory() *directory {
	return &directory{entries: make(map[string]*entry)}
}

func (d directory) MarshalJSON() ([]byte, error) {
	var data bytes.Buffer
	data.WriteByte('{')
	for i, name := range d.names {
		if i != 0 {
			data.WriteByte(',')
		}
		key, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(d.entries[name])
		if err != nil {
			return nil, err
		}
		data.Write(key)
		data.WriteByte(':')
		data.Write(value)
	}
	data.WriteByte('}')
	return data.Bytes(), nil
}

// Keep the archive's key order for the list command.
func (d *directory) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return errors.New("files must be an object")
	}
	*d = *newDirectory()
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		name := token.(string)
		if !validName(name) {
			return fmt.Errorf("invalid entry name %q", name)
		}
		if _, exists := d.entries[name]; exists {
			return fmt.Errorf("duplicate entry name %q", name)
		}
		var node *entry
		if err := decoder.Decode(&node); err != nil {
			return fmt.Errorf("entry %q: %w", name, err)
		}
		if node == nil {
			return fmt.Errorf("entry %q is null", name)
		}
		d.entries[name] = node
		d.names = append(d.names, name)
	}
	_, err = decoder.Token()
	// JavaScript enumerates array-index keys numerically before other keys.
	slices.SortStableFunc(d.names, func(a, b string) int {
		return cmp.Compare(jsIndex(a), jsIndex(b))
	})
	return err
}

func jsIndex(name string) int64 {
	n, err := strconv.ParseUint(name, 10, 32)
	if err != nil || strconv.FormatUint(n, 10) != name {
		return 1<<32 - 1
	}
	return int64(n)
}

func validName(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "/\\\x00")
}

// Paths in the index use slash separators. Windows archives may store link
// targets with backslashes.
func archivePath(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if !fs.ValidPath(name) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid archive path %q", name)
	}
	return name, nil
}

type Archive struct {
	file      *os.File
	sidecar   string
	dataStart int64
	files     *directory
}

func Open(name string) (*Archive, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	archive, err := readArchive(file)
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("read %q: %w", name, err)
	}
	return archive, nil
}

func readArchive(file *os.File) (*Archive, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("archive must be a regular file")
	}
	var prefix [16]byte
	if _, err := io.ReadFull(file, prefix[:]); err != nil {
		return nil, err
	}
	headerSize := int64(binary.LittleEndian.Uint32(prefix[4:8]))
	jsonSize := int64(binary.LittleEndian.Uint32(prefix[12:16]))
	if binary.LittleEndian.Uint32(prefix[:4]) != 4 ||
		int64(binary.LittleEndian.Uint32(prefix[8:12])) != headerSize-4 ||
		8+align4(jsonSize) != headerSize || headerSize > maxHeaderSize ||
		8+headerSize > info.Size() {
		return nil, errors.New("invalid ASAR header size")
	}
	data := make([]byte, jsonSize)
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, err
	}
	var header index
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("invalid ASAR header: %w", err)
	}
	if header.Files == nil {
		return nil, errors.New("ASAR header is missing files")
	}
	dataStart := 8 + headerSize
	dataSize := info.Size() - dataStart
	if err := walk(header.Files, "", func(name string, e *entry) error {
		if err := validateEntry(e, dataSize); err != nil {
			return fmt.Errorf("entry %q: %w", name, err)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &Archive{file, file.Name() + ".unpacked", dataStart, header.Files}, nil
}

func validateEntry(e *entry, dataSize int64) error {
	switch {
	case e.Files != nil:
		if e.Size != nil || e.Link != "" || e.Offset != "" {
			return errors.New("invalid directory metadata")
		}
	case e.Link != "":
		if e.Size != nil || e.Offset != "" {
			return errors.New("invalid link metadata")
		}
		target, err := archivePath(e.Link)
		if err != nil {
			return err
		}
		e.Link = target
	default:
		if e.Size == nil || *e.Size < 0 {
			return errors.New("missing or invalid file size")
		}
		if e.Unpacked && e.Offset == "" {
			return nil
		}
		offset, err := strconv.ParseUint(e.Offset, 10, 63)
		if err != nil || int64(offset) > dataSize || *e.Size > dataSize-int64(offset) {
			return errors.New("file range lies outside the archive")
		}
		e.offset = int64(offset)
	}
	return nil
}

func align4(n int64) int64 { return (n + 3) &^ 3 }

func encodeHeader(files *directory) ([]byte, error) {
	data, err := json.Marshal(index{files})
	if err != nil {
		return nil, err
	}
	headerSize := 8 + align4(int64(len(data)))
	if headerSize > maxHeaderSize {
		return nil, errors.New("ASAR header exceeds size limit")
	}
	result := make([]byte, 8+headerSize)
	binary.LittleEndian.PutUint32(result[:4], 4)
	binary.LittleEndian.PutUint32(result[4:8], uint32(headerSize))
	binary.LittleEndian.PutUint32(result[8:12], uint32(headerSize-4))
	binary.LittleEndian.PutUint32(result[12:16], uint32(len(data)))
	copy(result[16:], data)
	return result, nil
}

func walk(dir *directory, base string, visit func(string, *entry) error) error {
	for _, child := range dir.names {
		name := path.Join(base, child)
		e := dir.entries[child]
		if err := visit(name, e); err != nil {
			return err
		}
		if e.Files != nil {
			if err := walk(e.Files, name, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Archive) Close() error { return a.file.Close() }

func (a *Archive) List(out io.Writer, states bool) error {
	return walk(a.files, "", func(name string, e *entry) error {
		prefix := ""
		if states {
			prefix = "pack   : "
			if e.Unpacked {
				prefix = "unpack : "
			}
		}
		_, err := fmt.Fprintln(out, prefix+filepath.FromSlash("/"+name))
		return err
	})
}

func (a *Archive) resolve(name string) (string, *entry, error) {
	for hops := 0; ; hops++ {
		dir := a.files
		prefix := ""
		for rest := name; ; {
			part, tail, more := strings.Cut(rest, "/")
			e := dir.entries[part]
			if e == nil {
				return "", nil, fmt.Errorf("%q: %w", name, fs.ErrNotExist)
			}
			prefix = path.Join(prefix, part)
			if e.Link != "" {
				if hops == maxSymlinkDepth {
					return "", nil, errors.New("too many symbolic link levels")
				}
				name = path.Join(e.Link, tail)
				break
			}
			if !more {
				return prefix, e, nil
			}
			if e.Files == nil {
				return "", nil, fmt.Errorf("%q is not a directory", prefix)
			}
			rest, dir = tail, e.Files
		}
	}
}
