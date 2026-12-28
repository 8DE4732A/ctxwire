package main

import (
	"errors"
	"flag"
	"math"
	"strconv"
	"strings"
)

func parseCacheSize(s string) (int64, error) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, errors.New("expected a positive whole number, for example 1G")
	}
	var multiplier int64 = 1
	switch strings.ToUpper(s[i:]) {
	case "":
	case "K", "KIB":
		multiplier = 1 << 10
	case "M", "MIB":
		multiplier = 1 << 20
	case "G", "GIB":
		multiplier = 1 << 30
	case "T", "TIB":
		multiplier = 1 << 40
	default:
		return 0, errors.New("use bytes or a binary suffix K/M/G/T or KiB/MiB/GiB/TiB")
	}
	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil || n > math.MaxInt64/multiplier {
		return 0, errors.New("cache size exceeds 9223372036854775807 bytes")
	}
	if n == 0 {
		return 0, errors.New("cache size must be positive")
	}
	return n * multiplier, nil
}

func cacheSizeFlags(fs *flag.FlagSet) *int64 {
	capacity := int64(1 << 30)
	seen := false
	set := func(n int64, err error) error {
		if seen {
			return errors.New("specify only one of -cache-size or -bytes, once")
		}
		if err != nil {
			return err
		}
		if n < maxChunk {
			return errors.New("minimum cache size is 64K (65536 bytes)")
		}
		capacity = n
		seen = true
		return nil
	}
	fs.Func("cache-size", "server cache limit in bytes or case-insensitive binary K/M/G/T or KiB/MiB/GiB/TiB (minimum 64K, default 1G = 1024M)", func(s string) error { return set(parseCacheSize(s)) })
	fs.Func("bytes", "deprecated server cache limit in bytes, use -cache-size instead", func(s string) error {
		// Preserve flag.Int64's base detection for existing scripts.
		return set(strconv.ParseInt(s, 0, 64))
	})
	return &capacity
}
