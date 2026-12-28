package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"

	"github.com/klauspost/compress/zstd"
)

const (
	maxBody  = 16 << 20
	maxFrame = maxBody + (256 << 10)
	minChunk = 4096
	maxChunk = 65536
)

type digest = [32]byte

var invalid = errors.New("invalid frame")
var missing = errors.New("missing chunk")

var gear = func() (g [256]uint64) {
	r := rand.New(rand.NewPCG(42, 77))
	for i := range g {
		g[i] = r.Uint64()
	}
	return
}()

func chunks(b []byte, visit func(digest, []byte)) {
	for len(b) > 0 {
		n := min(len(b), minChunk)
		var h uint64
		for n < min(len(b), maxChunk) {
			h = h<<1 + gear[b[n]]
			n++
			mask := uint64(32767)
			if n >= 16384 {
				mask = 8191
			}
			if h&mask == 0 {
				break
			}
		}
		visit(sha256.Sum256(b[:n]), b[:n])
		b = b[n:]
	}
}

var encoder = func() *zstd.Encoder {
	e, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		panic(err)
	}
	return e
}()

// Both representations share the uncompressed size and digest.
func pack(body []byte, known func(digest) bool) []byte {
	sum := sha256.Sum256(body)
	prefix := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	prefix = append(prefix, sum[:]...)
	prefix = append(prefix, 0)
	full := encoder.EncodeAll(body, prefix)
	if known == nil {
		return full
	}
	var delta []byte
	hits := 0
	chunks(body, func(id digest, b []byte) {
		delta = append(delta, id[:]...)
		if known(id) {
			hits++
			delta = binary.BigEndian.AppendUint32(delta, 0)
			return
		}
		delta = binary.BigEndian.AppendUint32(delta, uint32(len(b)))
		delta = append(delta, b...)
	})
	if hits == 0 {
		return full
	}
	alt := encoder.EncodeAll(delta, append([]byte(nil), prefix...))
	alt[36] = 1
	if len(alt) < len(full) {
		return alt
	}
	return full
}

func unpack(frame []byte, lookup func(digest) []byte) ([]byte, error) {
	if len(frame) < 37 || len(frame) > maxFrame || frame[36] > 1 {
		return nil, invalid
	}
	size := int(binary.BigEndian.Uint32(frame))
	if size > maxBody {
		return nil, invalid
	}
	dec, err := zstd.NewReader(bytes.NewReader(frame[37:]), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(8<<20))
	if err != nil {
		return nil, invalid
	}
	defer dec.Close()
	var out bytes.Buffer
	out.Grow(size)
	if frame[36] == 0 {
		if _, err = io.CopyN(&out, dec, int64(size)); err != nil {
			return nil, invalid
		}
	} else {
		for i := 0; out.Len() < size; i++ {
			var entry [36]byte
			if i >= 4096 {
				return nil, invalid
			}
			if _, err = io.ReadFull(dec, entry[:]); err != nil {
				return nil, invalid
			}
			id := digest(entry[:32])
			n := int(binary.BigEndian.Uint32(entry[32:]))
			if n > maxChunk {
				return nil, invalid
			}
			var data []byte
			if n == 0 {
				data = lookup(id)
				if len(data) == 0 || sha256.Sum256(data) != id {
					return nil, missing
				}
			} else {
				data = make([]byte, n)
				if _, err = io.ReadFull(dec, data); err != nil || sha256.Sum256(data) != id {
					return nil, invalid
				}
			}
			if len(data) > size-out.Len() || (len(data) < minChunk && len(data)+out.Len() != size) {
				return nil, invalid
			}
			out.Write(data)
		}
	}
	if n, e := dec.Read(make([]byte, 1)); n != 0 || e != io.EOF || sha256.Sum256(out.Bytes()) != digest(frame[4:36]) {
		return nil, invalid
	}
	return out.Bytes(), nil
}
