package asar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func decodeHeader(data []byte) (*directory, error) {
	var header map[string]json.RawMessage
	if err := json.Unmarshal(data, &header); err != nil || header == nil {
		return nil, errors.New("header must be an object")
	}
	raw, ok := header["files"]
	if !ok {
		return nil, errors.New("header is missing files")
	}
	return decodeDirectory(raw, "")
}

func decodeEntry(data []byte, name string) (*entry, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("entry %q must be an object", name)
	}
	e := new(entry)
	for _, field := range []struct {
		key string
		dst any
	}{
		{"size", &e.Size},
		{"offset", &e.Offset},
		{"link", &e.Link},
		{"unpacked", &e.Unpacked},
		{"executable", &e.Executable},
		{"integrity", &e.Integrity},
	} {
		if raw, ok := fields[field.key]; ok {
			if bytes.Equal(raw, []byte("null")) {
				return nil, fmt.Errorf("entry %q: %s must not be null", name, field.key)
			}
			if err := json.Unmarshal(raw, field.dst); err != nil {
				return nil, fmt.Errorf("entry %q: invalid %s: %w", name, field.key, err)
			}
		}
	}
	if _, ok := fields["link"]; ok && e.Link == "" {
		return nil, fmt.Errorf("entry %q: link must not be empty", name)
	}
	if _, ok := fields["offset"]; ok && e.Offset == "" {
		return nil, fmt.Errorf("entry %q: offset must not be empty", name)
	}
	if strings.Trim(e.Offset, "0123456789") != "" {
		return nil, fmt.Errorf("entry %q: offset must be a numeric string", name)
	}
	if raw, ok := fields["files"]; ok {
		children, err := decodeDirectory(raw, name)
		if err != nil {
			return nil, fmt.Errorf("directory %q: %w", name, err)
		}
		if e.Size != nil || e.Link != "" || e.Offset != "" {
			return nil, fmt.Errorf("entry %q: invalid directory metadata", name)
		}
		e.Files = children
	} else if e.Link != "" {
		if e.Size != nil || e.Offset != "" {
			return nil, fmt.Errorf("entry %q: invalid link metadata", name)
		}
	} else {
		if e.Size == nil || *e.Size < 0 {
			return nil, fmt.Errorf("entry %q: missing or invalid file size", name)
		}
		if !e.Unpacked && e.Offset == "" {
			return nil, fmt.Errorf("entry %q: packed file is missing an offset", name)
		}
	}
	return e, nil
}

func (i *integrity) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return errors.New("integrity must be an object")
	}
	// Pointer elements prevent JSON null from decoding to an empty string.
	var blocks []*string
	for _, field := range []struct {
		key string
		dst any
	}{
		{"algorithm", &i.Algorithm},
		{"hash", &i.Hash},
		{"blockSize", &i.BlockSize},
		{"blocks", &blocks},
	} {
		raw, ok := fields[field.key]
		if !ok || bytes.Equal(raw, []byte("null")) {
			return fmt.Errorf("%s is required and must not be null", field.key)
		}
		if err := json.Unmarshal(raw, field.dst); err != nil {
			return fmt.Errorf("invalid %s: %w", field.key, err)
		}
	}
	if i.BlockSize <= 0 {
		return errors.New("blockSize must be positive")
	}
	i.Blocks = make([]string, len(blocks))
	for index, block := range blocks {
		if block == nil {
			return fmt.Errorf("blocks[%d] must be a string", index)
		}
		i.Blocks[index] = *block
	}
	return nil
}
