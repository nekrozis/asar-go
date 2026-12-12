package asar

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// copyVerified checks the stream as it writes to a temporary file. Block sizes
// come from the archive header and do not control memory allocation.
func (i *integrity) copyVerified(dst io.Writer, src io.Reader, size int64) error {
	if i.Algorithm != "SHA256" {
		return fmt.Errorf("unsupported integrity algorithm %q", i.Algorithm)
	}
	blockSize := int64(i.BlockSize)
	blockCount := size / blockSize
	if size == 0 || size%blockSize != 0 {
		blockCount++
	}
	if int64(len(i.Blocks)) != blockCount {
		return fmt.Errorf("integrity block count mismatch: got %d, want %d", len(i.Blocks), blockCount)
	}

	fileHash, blockHash := sha256.New(), sha256.New()
	writer := io.MultiWriter(dst, fileHash, blockHash)
	remaining := size
	for index, want := range i.Blocks {
		blockHash.Reset()
		n := min(remaining, blockSize)
		if _, err := io.CopyN(writer, src, n); err != nil {
			return fmt.Errorf("read integrity block %d: %w", index, err)
		}
		if !strings.EqualFold(hex.EncodeToString(blockHash.Sum(nil)), want) {
			return fmt.Errorf("SHA-256 mismatch in block %d", index)
		}
		remaining -= n
	}
	if !strings.EqualFold(hex.EncodeToString(fileHash.Sum(nil)), i.Hash) {
		return errors.New("file SHA-256 mismatch")
	}
	return nil
}
