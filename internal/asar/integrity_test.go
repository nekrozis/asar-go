package asar

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCopyVerifiedWithCustomBlockSize(t *testing.T) {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	for _, tc := range []struct {
		name, payload string
		blocks        []string
	}{
		{"empty", "", []string{hash("")}},
		{"partial last block", "abc", []string{hash("ab"), hash("c")}},
		{"whole last block", "abcd", []string{hash("ab"), hash("cd")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := integrity{Algorithm: "SHA256", Hash: hash(tc.payload), BlockSize: 2, Blocks: tc.blocks}
			var out bytes.Buffer
			size := int64(len(tc.payload))
			if err := i.copyVerified(&out, strings.NewReader(tc.payload), size); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.payload {
				t.Errorf("wrote %q, want %q", out.String(), tc.payload)
			}
			i.Hash = hash("different")
			out.Reset()
			if err := i.copyVerified(&out, strings.NewReader(tc.payload), size); err == nil ||
				!strings.Contains(err.Error(), "file SHA-256 mismatch") {
				t.Fatalf("expected a whole-file hash mismatch, got %v", err)
			}
		})
	}
}
