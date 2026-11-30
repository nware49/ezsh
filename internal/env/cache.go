package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// VersionCache persists shell versions keyed by executable path, size and
// modification time, so slow probes (starting PowerShell) run once per
// shell upgrade rather than once per ezsh invocation.
type VersionCache struct {
	path    string
	mu      sync.Mutex
	entries map[string]string
	dirty   bool
}

// LoadVersionCache reads the cache file; a missing or corrupt file yields an
// empty cache.
func LoadVersionCache(path string) *VersionCache {
	c := &VersionCache{path: path, entries: map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &c.entries)
		if c.entries == nil {
			c.entries = map[string]string{}
		}
	}
	return c
}

// Get returns a cached version.
func (c *VersionCache) Get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v, ok
}

// Put stores a version.
func (c *VersionCache) Put(key, version string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[key] != version {
		c.entries[key] = version
		c.dirty = true
	}
}

// Save writes the cache if it changed. Errors are ignored: the cache is an
// optimisation only.
func (c *VersionCache) Save() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dirty || c.path == "" {
		return
	}
	if len(c.entries) > 64 {
		c.entries = map[string]string{} // bound growth; repopulates on demand
	}
	b, err := json.Marshal(c.entries)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(c.path), 0o700)
	_ = os.WriteFile(c.path, b, 0o600)
	c.dirty = false
}
