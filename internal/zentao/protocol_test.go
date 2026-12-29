package zentao

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestZenTaoProtocolAndAutoRelogin(t *testing.T) {
	const (
		account  = "dev"
		password = "pw-123456"
		randCode = "654321"
	)
	var (
		mu           sync.Mutex
		alive        = false
		myWorkMode   = "ok" // "ok" | "expired" | "redirect" | "denied"
		bugListShape = "array"
		calls        []string
	)
	record := func(s string) {
		mu.Lock()
		calls = append(calls, s)
		mu.Unlock()
	}

	// Minimal valid 1x1 PNG bytes
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	}

	const baseURL = "http://zentao.test"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record(r.Method + " " + r.URL.Path)
		mu.Lock()
		curAlive := alive
		curMode := myWorkMode
		curBugShape := bugListShape
		mu.Unlock()

		switch {
		case r.URL.Path == "/my-work-task.json":
			switch curMode {
			case "redirect":
				_, _ = w.Write([]byte("<html><title>用户登录</title>跳转 user-login</html>"))
				return
			case "denied":
				_ = json.NewEncoder(w).Encode(map[string]any{"result": "fail", "message": "您没有权限执行该操作"})
				return
			case "expired":
				_ = json.NewEncoder(w).Encode(map[string]any{"result": false, "message": "登录已超时，请重新登入!"})
				return
			}
			if !curAlive {
				_ = json.NewEncoder(w).Encode(map[string]any{"result": false, "message": "登录已超时，请重新登入!"})
				return
			}
			inner, _ := json.Marshal(map[string]any{
				"tasks": []map[string]any{{
					"id":            "101",
					"name":          "任务A",
					"status":        "wait",
					"assignedTo":    account,
					"openedBy":      "zhangsan",
					"project":       "49",
					"projectName":   "示例项目系统",
					"execution":     "58",
					"executionName": "第二批迭代",
					"module":        788,
					"estimate":      "16",
					"consumed":      "8",
					"left":          "8",
					"progress":      50,
					"storyID":       "8",
					"storyTitle":    "需求C",
					"fromBug":       "0",
					"desc":          `<p>看图</p><img src="{35861.png}" />`,
				}},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": string(inner)})

		case r.URL.Path == "/my-work-bug.json":
			bug := map[string]any{
				"id":          "202",
				"title":       "BugB",
				"severity":    2,
				"status":      "active",
				"project":     "49",
				"execution":   "56",
				"module":      "463",
				"product":     "12",
				"productName": "示例项目系统",
				"openedBy":    "lisi",
				"story":       "0",
			}
			var bugs any = []any{bug}
			if curBugShape == "dict" {
				bugs = map[string]any{"202": bug}
			}
			inner, _ := json.Marshal(map[string]any{"bugs": bugs})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": string(inner)})

		case r.URL.Path == "/my-work-story.json":
			inner, _ := json.Marshal(map[string]any{
				"stories": map[string]any{
					"8": map[string]any{
						"id":          "8",
						"title":       "需求C",
						"product":     "12",
						"productName": "示例项目系统",
						"stage":       "developing",
					},
				},
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": string(inner)})

		case r.URL.Path == "/api.php/v1/tasks/101":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            101,
				"name":          "任务A",
				"status":        "wait",
				"pri":           2,
				"desc":          "<p>做点事</p><img src=\"" + baseURL + "/file-read-35861.png\" />",
				"project":       49,
				"execution":     58,
				"executionName": "第二批迭代",
				"module":        788,
				"moduleTitle":   "核心模块/子模块",
				"estimate":      "16",
				"consumed":      "8",
				"left":          "8",
				"progress":      50,
				"assignedTo":    map[string]any{"id": 114, "account": account, "realname": "王五"},
				"openedBy":      map[string]any{"id": 29, "account": "zhangsan", "realname": "赵六"},
				"actions":       []any{},
			})

		case r.URL.Path == "/api.php/v1/stories/8":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     8,
				"title":  "需求C",
				"spec":   "<p>需求规格</p>",
				"status": "reviewing",
				"actions": []map[string]any{
					{
						"actor":   "张三",
						"action":  "opened",
						"date":    "2026-10-24 17:35:00",
						"desc":    "2026-10-24 17:35:00, 由 <strong>张三</strong> 创建。\n",
						"comment": "",
						"history": []any{},
					},
					{
						"actor":   "李四",
						"action":  "commented",
						"date":    "2026-10-25 10:00:00",
						"desc":    "2026-10-25 10:00:00, 由 李四 添加备注。",
						"comment": `<p>先等后端</p><img src="` + baseURL + `/file-read-36123.png" />`,
						"history": []map[string]any{
							{"fieldName": "状态", "old": "wait", "new": "doing"},
						},
					},
				},
			})

		case r.URL.Path == "/api.php/v1/stories/999":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))

		case r.URL.Path == "/user-login.html" && r.Method == http.MethodGet:
			w.Header().Set("Set-Cookie", "zentaosid=stub; path=/")
			_, _ = w.Write([]byte("<html>user-login</html>"))

		case r.URL.Path == "/user-refreshRandom.html":
			_, _ = w.Write([]byte(randCode))

		case r.URL.Path == "/user-login.html" && r.Method == http.MethodPost:
			headersOK := r.Header.Get("X-Requested-With") == "XMLHttpRequest" &&
				strings.Contains(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") &&
				r.Header.Get("Referer") == baseURL+"/user-login.html" &&
				r.Header.Get("Origin") == baseURL
			_ = r.ParseForm()
			bodyOK := r.FormValue("account") == account &&
				r.FormValue("password") == md5Hex(md5Hex(password)+randCode) &&
				r.FormValue("verifyRand") == randCode
			if !headersOK || !bodyOK {
				_ = json.NewEncoder(w).Encode(map[string]any{"result": "fail", "message": "登录被拒"})
				return
			}
			mu.Lock()
			alive = true
			mu.Unlock()
			w.Header().Add("Set-Cookie", "za=dev; path=/")
			w.Header().Add("Set-Cookie", "zp=oktoken; path=/")
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "locate": "/"})

		case r.URL.Path == "/file-read-35861.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	httpClient := &http.Client{
		Transport: handlerTransport{h: handler},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	ctx := context.Background()

	// 1. Direct client envelope tests
	c := NewClient(baseURL, httpClient)
	c.Restore(map[string]CookieEntry{"za": {Value: "dev"}, "zp": {Value: "stale"}})

	mu.Lock()
	myWorkMode = "expired"
	alive = true
	mu.Unlock()
	if _, err := c.FetchMyWork(ctx, KindTask); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired for timeout envelope, got %v", err)
	}

	mu.Lock()
	myWorkMode = "redirect"
	mu.Unlock()
	if _, err := c.FetchMyWork(ctx, KindTask); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired for redirect body, got %v", err)
	}

	mu.Lock()
	myWorkMode = "denied"
	mu.Unlock()
	if _, err := c.FetchMyWork(ctx, KindTask); err == nil || errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expected normal error for denied envelope, got %v", err)
	}

	mu.Lock()
	myWorkMode = "ok"
	bugListShape = "dict"
	mu.Unlock()
	bugs, err := c.FetchMyWork(ctx, KindBug)
	if err != nil || len(bugs) != 1 {
		t.Fatalf("expected 1 bug from dict shape, got %d, err=%v", len(bugs), err)
	}

	// 2. Service auto-relogin + caching + detail merge
	mu.Lock()
	alive = false
	bugListShape = "array"
	calls = nil
	mu.Unlock()

	savedCount := 0
	svc := NewService(ServiceOptions{
		CacheTTL:   60 * time.Second,
		HTTPClient: httpClient,
		OnSave: func(accounts []AccountRecord, activeID string) error {
			savedCount++
			return nil
		},
	})
	svc.LoadAccounts([]AccountRecord{{
		ID:       AccountID(baseURL, account),
		BaseURL:  baseURL,
		Account:  account,
		Password: password,
		Cookies:  map[string]CookieEntry{"za": {Value: "dev"}, "zp": {Value: "stale"}},
	}}, "")

	cards, _, cached, err := svc.FetchMine(ctx, false)
	if err != nil {
		t.Fatalf("FetchMine after auto-relogin failed: %v", err)
	}
	if cached || len(cards) != 3 {
		t.Fatalf("expected 3 fresh cards, got %d (cached=%v)", len(cards), cached)
	}
	if savedCount == 0 {
		t.Fatalf("expected updated cookies to be persisted after relogin")
	}

	// Verify attribution mapping (bare digits ignored, projectName preserved, placeholder image normalized)
	var taskCard, bugCard Card
	for _, card := range cards {
		if card.Kind == KindTask {
			taskCard = card
		}
		if card.Kind == KindBug {
			bugCard = card
		}
	}
	if taskCard.ProjectName != "示例项目系统" || taskCard.ExecutionName != "第二批迭代" {
		t.Fatalf("unexpected task attribution: %+v", taskCard)
	}
	if len(taskCard.Images) != 1 || taskCard.Images[0].URL != baseURL+"/file-read-35861.png" {
		t.Fatalf("expected normalized brace image URL, got %+v", taskCard.Images)
	}
	if bugCard.ProjectName != "" || bugCard.ExecutionName != "" || bugCard.ModuleTitle != "" {
		t.Fatalf("bare numeric IDs must not be treated as names: %+v", bugCard)
	}

	// Detail merges ProjectName from fallback card
	det101, err := svc.FetchDetail(ctx, KindTask, 101, &taskCard)
	if err != nil {
		t.Fatalf("FetchDetail task 101 failed: %v", err)
	}
	if det101.ProjectName != "示例项目系统" || det101.ModuleTitle != "核心模块/子模块" || det101.AssignedTo != "王五" {
		t.Fatalf("unexpected task detail merge: %+v", det101)
	}

	// Story v1 plural route (/stories/8) + actions parsing
	det8, err := svc.FetchDetail(ctx, KindStory, 8, nil)
	if err != nil {
		t.Fatalf("FetchDetail story 8 failed: %v", err)
	}
	if len(det8.Actions) != 2 || len(det8.Actions[1].Images) != 1 || len(det8.Actions[1].History) != 1 {
		t.Fatalf("unexpected story actions: %+v", det8.Actions)
	}
	if _, err := svc.FetchDetail(ctx, KindStory, 999, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for story 999, got %v", err)
	}

	// Image download + SSRF block + disk cache
	cacheDir := t.TempDir()
	imgPath, err := svc.DownloadImage(ctx, baseURL+"/file-read-35861.png", cacheDir)
	if err != nil {
		t.Fatalf("DownloadImage failed: %v", err)
	}
	if st, err := os.Stat(imgPath); err != nil || st.Size() == 0 {
		t.Fatalf("downloaded image missing on disk: %s (%v)", imgPath, err)
	}
	if !strings.HasPrefix(imgPath, filepath.Clean(cacheDir)) {
		t.Fatalf("image saved outside cacheDir: %s", imgPath)
	}
	if _, err := svc.DownloadImage(ctx, "http://evil.example/file-read-1.png", cacheDir); !errors.Is(err, ErrBadImageURL) {
		t.Fatalf("expected ErrBadImageURL for cross-origin URL, got %v", err)
	}
	if _, err := svc.DownloadImage(ctx, baseURL+"/secret/config.php", cacheDir); !errors.Is(err, ErrBadImageURL) {
		t.Fatalf("expected ErrBadImageURL for disallowed path prefix, got %v", err)
	}
}

type handlerTransport struct {
	h http.Handler
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}
