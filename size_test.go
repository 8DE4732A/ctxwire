package main

import (
	"flag"
	"io"
	"math"
	"strings"
	"testing"
)

func TestParseCacheSize(t *testing.T) {
	for s, want := range map[string]int64{
		"1K": 1024, "2kIb": 2048, "1024M": 1 << 30, "1G": 1 << 30, "1GiB": 1 << 30, "2g": 2 << 30, "3mIB": 3 << 20, "4T": 4 << 40, "5tib": 5 << 40, "065536": 65536, "9223372036854775807": math.MaxInt64, "8388607T": 8388607 << 40,
	} {
		if n, e := parseCacheSize(s); e != nil || n != want {
			t.Errorf("%q got %d, %v want %d", s, n, e, want)
		}
	}
	for _, s := range []string{"", "0", "00K", "-1G", "+1G", "1.5G", "1e9", "G", "1GB", "1Mi", "1 G", " 1G", "1G ", "1G2M", "0x10000", "9223372036854775808", "8388608TiB", "18446744073709551616M"} {
		if _, e := parseCacheSize(s); e == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
func TestCacheSizeFlags(t *testing.T) {
	for _, tc := range []struct {
		args    string
		want    int64
		problem string
	}{
		{"", 1 << 30, ""}, {"-cache-size 1024M", 1 << 30, ""}, {"-cache-size=64K", 65536, ""}, {"-bytes 1073741824", 1 << 30, ""}, {"-bytes=0x10000", 65536, ""},
		{"-cache-size 63K", 0, "minimum"}, {"-bytes 0", 0, "minimum"}, {"-bytes -1", 0, "minimum"}, {"-bytes 1G", 0, "invalid syntax"}, {"-cache-size=", 0, "positive"}, {"-cache-size 8388608T", 0, "exceeds"},
		{"-bytes 65536 -cache-size 64K", 0, "only one"}, {"-cache-size 1G -bytes 65536", 0, "only one"}, {"-cache-size 1G -cache-size 2G", 0, "only one"}, {"-bytes 65536 -bytes 65537", 0, "only one"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			fs := flag.NewFlagSet("ctxwire", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			n := cacheSizeFlags(fs)
			err := fs.Parse(strings.Fields(tc.args))
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) {
					t.Errorf("wanted %q, got %v", tc.problem, err)
				}
			} else if err != nil || *n != tc.want {
				t.Errorf("got %d, %v want %d", *n, err, tc.want)
			}
		})
	}
}
