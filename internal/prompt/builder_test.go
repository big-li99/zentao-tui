package prompt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/big-li99/zentao-tui/internal/zentao"
)

type fakeFetcher struct {
	details map[string]zentao.Detail
}

func (f *fakeFetcher) FetchDetail(_ context.Context, kind zentao.Kind, id int, _ *zentao.Card) (zentao.Detail, error) {
	k := zentao.Card{Kind: kind, ID: id}.Key()
	return f.details[k], nil
}

func (f *fakeFetcher) DownloadImage(_ context.Context, imgURL, cacheRoot string) (string, error) {
	name := zentao.ImageDisplayName(imgURL)
	if name == "" {
		name = "img.png"
	}
	p := filepath.Join(cacheRoot, name)
	_ = os.MkdirAll(cacheRoot, 0o700)
	_ = os.WriteFile(p, []byte("png"), 0o600)
	return p, nil
}

func TestBuilderInlineAndSmartFileRef(t *testing.T) {
	pri := 1
	card := zentao.Card{
		Kind:        zentao.KindBug,
		ID:          202,
		Title:       "导出 Excel 日期错乱",
		Status:      "active",
		Pri:         &pri,
		ProductName: "财务系统",
		URL:         "http://zt.test/bug-view-202.html",
		Images: []zentao.ImageRef{
			{URL: "http://zt.test/file-read-err.png", Name: "err.png"},
		},
	}
	det := zentao.Detail{
		Card: card,
		Desc: "1. 点击导出\n2. 日期变成 1970 [图片：err.png]",
		Actions: []zentao.Action{
			{
				Actor:   "张三",
				Date:    "2026-12-28 14:20:00",
				Desc:    "由 张三 添加备注。",
				Comment: "测试环境复现了 [图片：log.png]",
				Images:  []zentao.ImageRef{{URL: "http://zt.test/file-read-log.png", Name: "log.png"}},
				History: []zentao.HistoryItem{{Field: "状态", Old: "wait", New: "active"}},
			},
		},
	}

	b := NewBuilder(&fakeFetcher{details: map[string]zentao.Detail{"bug-202": det}})
	imgDir := filepath.Join(t.TempDir(), "images")
	promptDir := filepath.Join(t.TempDir(), "prompts")

	res, err := b.Build(context.Background(), []zentao.Card{card}, nil, BuildOptions{
		IncludeActions: true,
		DownloadImages: true,
		Instruction:    "仅定位原因，先不要改代码",
		ImageCacheDir:  imgDir,
		PromptsDir:     promptDir,
		Now:            time.Date(2026, 12, 29, 21, 30, 0, 0, time.Local),
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if res.UsedFileRef {
		t.Fatalf("expected inline mode for small prompt")
	}
	if !strings.Contains(res.Markdown, "## 禅道Bug #202：导出 Excel 日期错乱") {
		t.Fatalf("missing title in markdown:\n%s", res.Markdown)
	}
	if strings.Contains(res.Markdown, "[图片：err.png]") {
		t.Fatalf("expected image markers stripped from body:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, filepath.Join(imgDir, "err.png")) || !strings.Contains(res.Markdown, filepath.Join(imgDir, "log.png")) {
		t.Fatalf("expected both downloaded image paths in markdown:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "## 处理要求\n\n仅定位原因，先不要改代码") {
		t.Fatalf("missing instruction section:\n%s", res.Markdown)
	}
	if _, err := os.Stat(res.PromptFile); err != nil {
		t.Fatalf("expected archived prompt file at %s: %v", res.PromptFile, err)
	}

	// Exceeding MaxInlineBytes should automatically switch to file-reference payload
	resBig, err := b.Build(context.Background(), []zentao.Card{card}, nil, BuildOptions{
		IncludeActions: true,
		DownloadImages: true,
		ImageCacheDir:  imgDir,
		PromptsDir:     promptDir,
		MaxInlineBytes: 64,
	})
	if err != nil {
		t.Fatalf("Build big failed: %v", err)
	}
	if !resBig.UsedFileRef || !strings.Contains(resBig.Payload, resBig.PromptFile) {
		t.Fatalf("expected auto file-ref fallback, got used=%v payload=%q", resBig.UsedFileRef, resBig.Payload)
	}
}
