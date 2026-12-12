package asar

import (
	"strings"
	"testing"
)

func TestDecodeHeaderStructure(t *testing.T) {
	for _, good := range []string{
		`{"files":{}}`,
		`{"files":{"dir":{"files":{}},"link":{"link":"dir"}}}`,
		`{"files":{"file":{"size":0,"offset":"0","executable":false},"external":{"size":0,"unpacked":true}}}`,
		`{"files":{"file":{"size":0,"offset":"0","integrity":{"algorithm":"SHA256","hash":"abc","blockSize":4,"blocks":["abc"]}}}}`,
	} {
		if _, err := decodeHeader([]byte(good)); err != nil {
			t.Errorf("rejecting %s: %v", good, err)
		}
	}
	for _, tc := range []struct {
		name, header, want string
	}{
		{"null root", `null`, "header must be an object"},
		{"array root", `[]`, "header must be an object"},
		{"missing files", `{}`, "header is missing files"},
		{"null root files", `{"files":null}`, "files must be an object"},
		{"array directory files", `{"files":{"dir":{"files":[]}}}`, "files must be an object"},
		{"null directory files", `{"files":{"dir":{"files":null,"link":"other"}}}`, "files must be an object"},
		{"null entry", `{"files":{"file":null}}`, "must be an object"},
		{"empty link", `{"files":{"file":{"link":"","size":0,"offset":"0"}}}`, "link must not be empty"},
		{"empty offset", `{"files":{"file":{"size":0,"offset":"","unpacked":true}}}`, "offset must not be empty"},
		{"null link", `{"files":{"file":{"link":null,"size":0,"offset":"0"}}}`, "link must not be null"},
		{"null offset", `{"files":{"file":{"size":0,"offset":null,"unpacked":true}}}`, "offset must not be null"},
		{"null size", `{"files":{"file":{"size":null,"offset":"0"}}}`, "size must not be null"},
		{"null unpacked", `{"files":{"file":{"size":0,"offset":"0","unpacked":null}}}`, "unpacked must not be null"},
		{"null executable", `{"files":{"dir":{"files":{"file":{"size":0,"offset":"0","executable":null}}}}}`, `entry "dir/file": executable must not be null`},
		{"null integrity", `{"files":{"file":{"size":0,"offset":"0","integrity":null}}}`, "integrity must not be null"},
		{"non-string offset", `{"files":{"dir":{"files":{"file":{"size":0,"offset":1}}}}}`, `entry "dir/file": invalid offset`},
		{"missing algorithm", integrityHeader(`"hash":"abc","blockSize":4,"blocks":[]`), "algorithm is required"},
		{"null hash", integrityHeader(`"algorithm":"SHA256","hash":null,"blockSize":4,"blocks":[]`), "hash is required"},
		{"null blocks", integrityHeader(`"algorithm":"SHA256","hash":"abc","blockSize":4,"blocks":null`), "blocks is required"},
		{"null block", integrityHeader(`"algorithm":"SHA256","hash":"abc","blockSize":4,"blocks":[null]`), "blocks[0] must be a string"},
		{"non-positive block size", integrityHeader(`"algorithm":"SHA256","hash":"abc","blockSize":0,"blocks":[]`), "blockSize must be positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeHeader([]byte(tc.header))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("decode error = %v; want %q", err, tc.want)
			}
		})
	}
}

func integrityHeader(fields string) string {
	return `{"files":{"file":{"size":0,"offset":"0","integrity":{` + fields + `}}}}`
}
