package main

// Media hash: identifies the video file so members with different files
// are refused.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
)

const (
	hashChunks    = 16        // how many evenly spaced chunks mediaHash reads
	hashChunkSize = 64 * 1024 // bytes per chunk
)

// mediaHash identifies a video file quickly: a SHA-256 of its size plus
// 16 evenly spaced 64 KB chunks (the whole file if it is smaller than
// that). Reading about 1 MB keeps it instant even for multi-GB files. Two
// files that differ only outside the chunks get the same hash; that's fine
// for catching "you opened the wrong file", not for deliberate collisions.
func mediaHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()

	h := sha256.New()
	binary.Write(h, binary.BigEndian, size)
	if size <= hashChunks*hashChunkSize {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	buf := make([]byte, hashChunkSize)
	for i := int64(0); i < hashChunks; i++ {
		off := i * (size - hashChunkSize) / (hashChunks - 1) // first chunk at 0, last ends at size
		if _, err := f.ReadAt(buf, off); err != nil {
			return "", err
		}
		h.Write(buf)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
