package main

// Media hash of a file: same file, same hash.

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFile writes data to a new file in a temp dir and returns its path.
func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func hashOf(t *testing.T, path string) string {
	t.Helper()
	h, err := mediaHash(path)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMediaHash(t *testing.T) {
	big := make([]byte, 5*hashChunks*hashChunkSize) // big enough to be sampled
	for i := range big {
		big[i] = byte(i * 7)
	}
	base := hashOf(t, writeFile(t, "a.mp4", big))

	if got := hashOf(t, writeFile(t, "copy.mp4", big)); got != base {
		t.Error("same content, different name: hashes differ")
	}

	changed := append([]byte(nil), big...)
	changed[0]++ // inside the first chunk
	if hashOf(t, writeFile(t, "changed.mp4", changed)) == base {
		t.Error("changed byte in a sampled chunk: same hash")
	}

	if hashOf(t, writeFile(t, "short.mp4", big[:len(big)-1])) == base {
		t.Error("different size: same hash")
	}

	small := []byte("tiny video")
	if hashOf(t, writeFile(t, "s1.mp4", small)) != hashOf(t, writeFile(t, "s2.mp4", small)) {
		t.Error("small files, same content: hashes differ")
	}

	if _, err := mediaHash(filepath.Join(t.TempDir(), "missing.mp4")); err == nil {
		t.Error("missing file: no error")
	}
}
