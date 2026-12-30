package zentao

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeSizedFile(t *testing.T, path string, size int, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestPruneImageCacheTTLAndLRUAndTempFiles(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	expired := filepath.Join(root, "acct-old", "aaa_old.png")
	oldestKept := filepath.Join(root, "acct-a", "bbb_1.png")
	middleKept := filepath.Join(root, "acct-a", "ccc_2.png")
	newestKept := filepath.Join(root, "acct-b", "ddd_3.png")
	freshTmp := filepath.Join(root, "acct-b", "eee_4.png.tmp")
	staleTmp := filepath.Join(root, "acct-b", "fff_5.png.tmp")

	writeSizedFile(t, expired, 100, now.Add(-8*24*time.Hour))
	writeSizedFile(t, oldestKept, 60, now.Add(-3*24*time.Hour))
	writeSizedFile(t, middleKept, 60, now.Add(-2*24*time.Hour))
	writeSizedFile(t, newestKept, 60, now.Add(-1*24*time.Hour))
	writeSizedFile(t, freshTmp, 50, now.Add(-1*time.Minute))
	writeSizedFile(t, staleTmp, 40, now.Add(-30*time.Minute))

	// TTL = 7d removes expired (100B) and staleTmp (40B).
	// Remaining image bytes = 180B; maxBytes = 120B evicts oldestKept (60B).
	removed, freed := pruneImageCacheAt(root, now, 7*24*time.Hour, 120)
	if removed != 3 || freed != 200 {
		t.Fatalf("expected removed=3 freed=200, got removed=%d freed=%d", removed, freed)
	}

	// Expired file and its now-empty account directory should be gone.
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expected expired file removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "acct-old")); !os.IsNotExist(err) {
		t.Fatalf("expected empty account dir removed, err=%v", err)
	}
	// Oldest file within TTL should be evicted by LRU size cap.
	if _, err := os.Stat(oldestKept); !os.IsNotExist(err) {
		t.Fatalf("expected oldestKept evicted by size cap, err=%v", err)
	}
	// Newer files and fresh in-flight .tmp file must remain.
	for _, keep := range []string{middleKept, newestKept, freshTmp} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain, err=%v", keep, err)
		}
	}
	// Stale .tmp file should be removed.
	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("expected staleTmp removed, err=%v", err)
	}
	// Cache root itself must still exist.
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		t.Fatalf("expected cache root to remain, err=%v", err)
	}
}

func TestDownloadImageHitRefreshesMtime(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
	const baseURL = "http://zentao.test"
	httpClient := &http.Client{
		Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		})},
	}

	svc := NewService(ServiceOptions{HTTPClient: httpClient})
	if _, err := svc.Configure(baseURL, "alice", "pw", "test"); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	// Mark client as logged in to skip login handshake.
	svc.mu.RLock()
	svc.sessions[svc.activeID].client.Restore(map[string]CookieEntry{"zentaosid": {Value: "sid"}})
	svc.sessions[svc.activeID].lastProbeAt = time.Now()
	svc.mu.RUnlock()

	cacheRoot := t.TempDir()
	imgURL := baseURL + "/file-read-100.png"
	p, err := svc.DownloadImage(context.Background(), imgURL, cacheRoot)
	if err != nil {
		t.Fatalf("first DownloadImage: %v", err)
	}

	oldTime := time.Now().Add(-6 * 24 * time.Hour)
	if err := os.Chtimes(p, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	// Second call should hit disk cache and refresh mtime.
	p2, err := svc.DownloadImage(context.Background(), imgURL, cacheRoot)
	if err != nil || p2 != p {
		t.Fatalf("second DownloadImage: path=%s err=%v", p2, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if time.Since(st.ModTime()) > time.Minute {
		t.Fatalf("expected cache hit to refresh mtime, got %v", st.ModTime())
	}
}

func TestClearAccountImageCache(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	aFile := filepath.Join(root, "acct-a", "1.png")
	bFile := filepath.Join(root, "acct-b", "2.png")
	writeSizedFile(t, aFile, 16, now)
	writeSizedFile(t, bFile, 16, now)

	if err := ClearAccountImageCache(root, "../escape"); err == nil {
		t.Fatal("expected error for path traversal accountID")
	}
	if err := ClearAccountImageCache(root, "acct-a"); err != nil {
		t.Fatalf("ClearAccountImageCache: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "acct-a")); !os.IsNotExist(err) {
		t.Fatalf("expected acct-a removed, err=%v", err)
	}
	if _, err := os.Stat(bFile); err != nil {
		t.Fatalf("expected acct-b untouched, err=%v", err)
	}
}
