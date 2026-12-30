package zentao

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultImageDiskCacheTTL is how long an unused image stays in the local disk cache.
	DefaultImageDiskCacheTTL = 7 * 24 * time.Hour
	// DefaultImageDiskCacheMaxBytes caps total disk usage of the local image cache.
	DefaultImageDiskCacheMaxBytes int64 = 100 * 1024 * 1024 // 100 MiB

	staleTempFileTTL = 10 * time.Minute
)

// PruneImageCache removes expired image files (older than maxAge) and then evicts
// least-recently-used files until total cache size fits within maxBytes.
// Empty account subdirectories under cacheRoot are also removed.
func PruneImageCache(cacheRoot string, maxAge time.Duration, maxBytes int64) (removed int, freed int64) {
	return pruneImageCacheAt(cacheRoot, time.Now(), maxAge, maxBytes)
}

type diskCacheFile struct {
	path    string
	size    int64
	modTime time.Time
}

func pruneImageCacheAt(cacheRoot string, now time.Time, maxAge time.Duration, maxBytes int64) (removed int, freed int64) {
	cacheRoot = strings.TrimSpace(cacheRoot)
	if cacheRoot == "" {
		return 0, 0
	}
	if st, err := os.Stat(cacheRoot); err != nil || !st.IsDir() {
		return 0, 0
	}

	var kept []diskCacheFile
	var totalBytes int64

	_ = filepath.WalkDir(cacheRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		age := now.Sub(info.ModTime())
		if strings.HasSuffix(d.Name(), ".tmp") {
			if age > staleTempFileTTL {
				if os.Remove(path) == nil {
					removed++
					freed += info.Size()
				}
			}
			return nil
		}
		if maxAge > 0 && age > maxAge {
			if os.Remove(path) == nil {
				removed++
				freed += info.Size()
			}
			return nil
		}
		kept = append(kept, diskCacheFile{
			path:    path,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		totalBytes += info.Size()
		return nil
	})

	if maxBytes > 0 && totalBytes > maxBytes {
		sort.Slice(kept, func(i, j int) bool {
			if !kept[i].modTime.Equal(kept[j].modTime) {
				return kept[i].modTime.Before(kept[j].modTime)
			}
			return kept[i].path < kept[j].path
		})
		for _, f := range kept {
			if totalBytes <= maxBytes {
				break
			}
			if os.Remove(f.path) == nil {
				removed++
				freed += f.size
				totalBytes -= f.size
			}
		}
	}

	// Remove empty immediate subdirectories (e.g. per-account folders) without deleting cacheRoot.
	if entries, err := os.ReadDir(cacheRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			sub := filepath.Join(cacheRoot, e.Name())
			if children, err := os.ReadDir(sub); err == nil && len(children) == 0 {
				_ = os.Remove(sub)
			}
		}
	}

	return removed, freed
}

// ClearAccountImageCache removes the cached image directory for a single account.
func ClearAccountImageCache(cacheRoot, accountID string) error {
	cacheRoot = strings.TrimSpace(cacheRoot)
	accountID = strings.TrimSpace(accountID)
	if cacheRoot == "" || accountID == "" {
		return nil
	}
	if accountID == "." || accountID == ".." || filepath.Base(accountID) != accountID || strings.ContainsAny(accountID, `/\`) {
		return errors.New("invalid account ID")
	}
	return os.RemoveAll(filepath.Join(cacheRoot, accountID))
}
