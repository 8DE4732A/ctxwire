package main

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const ttl = 24 * time.Hour

type item struct {
	name string
	size int64
	used time.Time
}
type cache struct {
	hits, misses, evictions uint64
	sync.Mutex
	dir          string
	limit, total int64
	index        map[string]*list.Element
	order        list.List
}

func openCache(dir string, limit int64) (*cache, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&077 != 0 {
		return nil, invalid
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	c := &cache{dir: dir, limit: limit, index: make(map[string]*list.Element)}
	var entries []item
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".pending-") {
			os.Remove(filepath.Join(dir, f.Name()))
			continue
		}
		name, err := hex.DecodeString(f.Name())
		if err != nil || len(name) != 64 {
			continue
		}
		s, err := f.Info()
		if err != nil || !s.Mode().IsRegular() || s.Size() > maxChunk || s.Mode().Perm()&077 != 0 {
			return nil, invalid
		}
		entries = append(entries, item{f.Name(), s.Size(), s.ModTime()})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].used.Before(entries[j].used) })
	for _, v := range entries {
		c.add(v)
	}
	return c, c.prune()
}
func (c *cache) add(v item) {
	c.total += v.size
	c.index[v.name] = c.order.PushBack(v)
}
func (c *cache) prune() error {
	for e := c.order.Front(); e != nil; e = c.order.Front() {
		v := e.Value.(item)
		if c.total <= c.limit && len(c.index) <= 65536 && time.Since(v.used) < ttl {
			break
		}
		if err := os.Remove(filepath.Join(c.dir, v.name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		c.drop(e)
		c.evictions++
	}
	return nil
}
func (c *cache) drop(e *list.Element) {
	v := c.order.Remove(e).(item)
	delete(c.index, v.name)
	c.total -= v.size
}
func key(ns, id digest) string { return hex.EncodeToString(ns[:]) + hex.EncodeToString(id[:]) }
func (c *cache) get(ns, id digest) []byte {
	c.Lock()
	defer c.Unlock()
	name := key(ns, id)
	e := c.index[name]
	if e == nil || time.Since(e.Value.(item).used) >= ttl {
		c.misses++
		return nil
	}
	var b []byte
	f, err := os.Open(filepath.Join(c.dir, name))
	if err == nil {
		b, err = io.ReadAll(io.LimitReader(f, maxChunk+1))
		f.Close()
	}
	if err != nil || sha256.Sum256(b) != id {
		c.drop(e)
		os.Remove(filepath.Join(c.dir, name))
		c.misses++
		return nil
	}
	c.hits++
	return b
}
func (c *cache) save(ns digest, body []byte) bool {
	c.Lock()
	defer c.Unlock()
	ok := c.prune() == nil
	var names []string
	chunks(body, func(id digest, b []byte) {
		if !ok {
			return
		}
		name := key(ns, id)
		names = append(names, name)
		path := filepath.Join(c.dir, name)
		now := time.Now()
		v := item{name, int64(len(b)), now}
		if e := c.index[name]; e != nil {
			if os.Chtimes(path, now, now) == nil {
				c.order.MoveToBack(e)
				e.Value = v
				return
			}
			c.drop(e)
		}
		f, err := os.CreateTemp(c.dir, ".pending-")
		if err != nil {
			ok = false
			return
		}
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
			ok = false
			return
		}
		c.add(v)
		ok = c.prune() == nil
	})
	// The tail of a large write may already have evicted its first chunks.
	for _, name := range names {
		if c.index[name] == nil {
			return false
		}
	}
	return ok
}
