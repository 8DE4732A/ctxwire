package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseFrameLimits(t *testing.T) {
	for _, b := range [][]byte{nil, bytes.Repeat([]byte("x"), maxBody)} {
		frame := pack(b, nil)
		got, e := unpack(frame, nil)
		if e != nil || !bytes.Equal(got, b) {
			t.Fatalf("size %d: %v", len(b), e)
		}
	}
	for _, bad := range [][]byte{make([]byte, maxFrame+1), pack([]byte("a"), nil)} {
		bad[0] = 1
		if _, e := unpack(bad, nil); e == nil {
			t.Fatal("accepted oversized input")
		}
	}
}
func TestSmallCacheAck(t *testing.T) {
	c := testCache(t, t.TempDir())
	c.limit = maxChunk
	if c.save(digest{}, synthetic(8)[:3*maxChunk]) {
		t.Fatal("acknowledged evicted chunks")
	}
}
func TestDamagedChunk(t *testing.T) {
	c := testCache(t, t.TempDir())
	b := []byte("example")
	id := sha256.Sum256(b)
	if !c.save(digest{}, b) {
		t.Fatal("save")
	}
	path := filepath.Join(c.dir, key(digest{}, id))
	if e := os.Truncate(path, maxChunk*2); e != nil {
		t.Fatal(e)
	}
	if c.get(digest{}, id) != nil || c.total != 0 {
		t.Fatal("oversized chunk")
	}
}
