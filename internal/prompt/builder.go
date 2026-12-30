package prompt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/big-li99/zentao-tui/internal/zentao"
)

const (
	// MaxInlineBytes is the threshold above which Auto mode switches to file-reference injection.
	MaxInlineBytes = 16 * 1024
	// MaxImages caps downloaded images per prompt (matching dsh-zentao-panel).
	MaxImages = 20
	// MaxActions caps timeline actions included per card.
	MaxActions = 30
	// MaxArchivedPrompts caps stored prompt snapshots on disk.
	MaxArchivedPrompts = 100
)

// Fetcher is the subset of zentao.Service needed by the prompt builder.
type Fetcher interface {
	FetchDetail(ctx context.Context, kind zentao.Kind, id int, fallback *zentao.Card) (zentao.Detail, error)
	DownloadImage(ctx context.Context, imgURL, cacheRoot string) (string, error)
}

// BuildOptions controls prompt generation and image/file behavior.
type BuildOptions struct {
	IncludeActions bool
	DownloadImages bool
	Instruction    string
	ImageCacheDir  string
	PromptsDir     string
	ForceFileRef   bool
	MaxInlineBytes int
	Now            time.Time
}

// DownloadedImage represents one resolved screenshot reference.
type DownloadedImage struct {
	Name      string
	URL       string
	LocalPath string
	Err       string
}

// BuildResult is the complete output of prompt assembly.
type BuildResult struct {
	Markdown    string
	PromptFile  string
	FileRefText string
	Payload     string
	UsedFileRef bool
	Images      []DownloadedImage
	Details     map[string]zentao.Detail
	Warnings    []string
}

// Builder assembles structured Markdown prompts and downloads authenticated ZenTao screenshots.
type Builder struct {
	fetcher Fetcher
}

// NewBuilder constructs a Builder backed by a ZenTao Fetcher.
func NewBuilder(f Fetcher) *Builder {
	return &Builder{fetcher: f}
}

// Build fetches missing details, downloads images, generates Markdown, archives it, and computes the smart-hybrid payload.
func (b *Builder) Build(ctx context.Context, cards []zentao.Card, cachedDetails map[string]*zentao.Detail, opts BuildOptions) (BuildResult, error) {
	if len(cards) == 0 {
		return BuildResult{}, fmt.Errorf("未选择任何禅道任务")
	}
	if opts.MaxInlineBytes <= 0 {
		opts.MaxInlineBytes = MaxInlineBytes
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	res := BuildResult{
		Details: make(map[string]zentao.Detail, len(cards)),
	}

	// 1. Fetch missing details concurrently (max 4 workers).
	type detailJob struct {
		idx  int
		card zentao.Card
	}
	type detailOut struct {
		key    string
		detail zentao.Detail
		ok     bool
		warn   string
	}
	var jobs []detailJob
	for i, c := range cards {
		k := c.Key()
		if cachedDetails != nil && cachedDetails[k] != nil {
			res.Details[k] = *cachedDetails[k]
			continue
		}
		if b.fetcher != nil {
			jobs = append(jobs, detailJob{idx: i, card: c})
		}
	}
	if len(jobs) > 0 {
		sem := make(chan struct{}, 4)
		outCh := make(chan detailOut, len(jobs))
		var wg sync.WaitGroup
		for _, job := range jobs {
			job := job
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				c := job.card
				det, err := b.fetcher.FetchDetail(ctx, c.Kind, c.ID, &c)
				if err != nil {
					outCh <- detailOut{
						key:  c.Key(),
						warn: fmt.Sprintf("%s #%d 详情拉取失败（已降级使用列表概要）：%v", zentao.KindLabel(c.Kind), c.ID, err),
					}
					return
				}
				outCh <- detailOut{key: c.Key(), detail: det, ok: true}
			}()
		}
		wg.Wait()
		close(outCh)
		for o := range outCh {
			if o.ok {
				res.Details[o.key] = o.detail
			} else if o.warn != "" {
				res.Warnings = append(res.Warnings, o.warn)
			}
		}
	}

	// 2. Collect deduplicated image refs across cards + visible recent actions (up to MaxImages).
	var imgRefs []zentao.ImageRef
	seenURL := make(map[string]struct{})
	addImg := func(list []zentao.ImageRef) {
		for _, img := range list {
			if len(imgRefs) >= MaxImages {
				return
			}
			if img.URL == "" {
				continue
			}
			if _, ok := seenURL[img.URL]; ok {
				continue
			}
			seenURL[img.URL] = struct{}{}
			imgRefs = append(imgRefs, img)
		}
	}
	for _, c := range cards {
		det, hasDet := res.Details[c.Key()]
		if hasDet && len(det.Images) > 0 {
			addImg(det.Images)
		} else {
			addImg(c.Images)
		}
		if opts.IncludeActions && hasDet {
			_, shown := visibleActions(det.Actions)
			for _, a := range shown {
				addImg(a.Images)
			}
		}
	}

	// 3. Download images concurrently if enabled.
	if opts.DownloadImages && len(imgRefs) > 0 && b.fetcher != nil && opts.ImageCacheDir != "" {
		downloaded := make([]DownloadedImage, len(imgRefs))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, ref := range imgRefs {
			i, ref := i, ref
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				localPath, err := b.fetcher.DownloadImage(ctx, ref.URL, opts.ImageCacheDir)
				if err != nil {
					downloaded[i] = DownloadedImage{Name: ref.Name, URL: ref.URL, Err: err.Error()}
					return
				}
				downloaded[i] = DownloadedImage{Name: ref.Name, URL: ref.URL, LocalPath: localPath}
			}()
		}
		wg.Wait()
		anyDownloaded := false
		for _, d := range downloaded {
			res.Images = append(res.Images, d)
			if d.LocalPath != "" {
				anyDownloaded = true
			}
			if d.Err != "" {
				res.Warnings = append(res.Warnings, fmt.Sprintf("截图 %s 下载失败：%s", d.Name, d.Err))
			}
		}
		if anyDownloaded {
			zentao.PruneImageCache(opts.ImageCacheDir, zentao.DefaultImageDiskCacheTTL, zentao.DefaultImageDiskCacheMaxBytes)
		}
	}

	// 4. Assemble Markdown.
	var sb strings.Builder
	if len(cards) > 1 {
		sb.WriteString(fmt.Sprintf("共 %d 项指派给我的禅道事项，请逐项分析处理：\n\n", len(cards)))
	}
	for i, c := range cards {
		if i > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		var detPtr *zentao.Detail
		if det, ok := res.Details[c.Key()]; ok {
			detPtr = &det
		}
		sb.WriteString(FormatCardMarkdown(c, detPtr, opts.IncludeActions))
	}

	// Attach downloaded image paths.
	var okImgs []DownloadedImage
	for _, img := range res.Images {
		if img.LocalPath != "" {
			okImgs = append(okImgs, img)
		}
	}
	if len(okImgs) > 0 {
		sb.WriteString("\n\n### 附件截图（请使用 Read 工具查看以下本地图片文件）\n")
		for i, img := range okImgs {
			sb.WriteString(fmt.Sprintf("%d. `%s`：`%s`\n", i+1, img.Name, img.LocalPath))
		}
	}

	// Append optional extra instruction.
	if instr := strings.TrimSpace(opts.Instruction); instr != "" {
		sb.WriteString("\n\n## 处理要求\n\n")
		sb.WriteString(instr)
	}

	res.Markdown = strings.TrimSpace(sb.String()) + "\n"

	// 5. Archive prompt markdown to disk.
	if opts.PromptsDir != "" {
		if p, err := savePromptFile(opts.PromptsDir, cards, res.Markdown, now); err == nil {
			res.PromptFile = p
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("保存提示词历史失败：%v", err))
		}
	}

	// 6. Compute smart-hybrid payload.
	if res.PromptFile != "" {
		res.FileRefText = FormatFileRefInstruction(cards, res.PromptFile, len(okImgs), opts.Instruction)
	}
	if (opts.ForceFileRef || len(res.Markdown) > opts.MaxInlineBytes) && res.FileRefText != "" {
		res.UsedFileRef = true
		res.Payload = res.FileRefText
	} else {
		res.UsedFileRef = false
		res.Payload = strings.TrimSpace(res.Markdown)
	}

	return res, nil
}

// FormatFileRefInstruction creates a concise single-line prompt referencing the archived markdown file.
func FormatFileRefInstruction(cards []zentao.Card, promptFile string, imageCount int, instruction string) string {
	var head string
	if len(cards) == 1 {
		c := cards[0]
		head = fmt.Sprintf("请使用 Read 工具阅读禅道%s #%d「%s」的完整任务上下文文件", zentao.KindLabel(c.Kind), c.ID, c.Title)
	} else {
		head = fmt.Sprintf("请使用 Read 工具阅读以下包含 %d 项禅道任务的完整上下文文件", len(cards))
	}
	extra := "（含描述、最近动态"
	if imageCount > 0 {
		extra += fmt.Sprintf("与 %d 张本地截图路径，请一并用 Read 查看截图", imageCount)
	}
	extra += "）"
	msg := fmt.Sprintf("%s%s，并按其中的要求开始处理：%s", head, extra, promptFile)
	if t := strings.TrimSpace(instruction); t != "" {
		// Keep single-line for clean non-bracketed fallback too.
		single := strings.Join(strings.Fields(t), " ")
		msg += " ｜ 处理要求：" + single
	}
	return msg
}

// FormatCardMarkdown renders a single ZenTao card (+ optional detail & timeline) as structured Markdown.
func FormatCardMarkdown(card zentao.Card, detail *zentao.Detail, includeActions bool) string {
	c := card
	if detail != nil {
		c = detail.Card
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("## 禅道%s #%d：%s", zentao.KindLabel(c.Kind), c.ID, c.Title))
	lines = append(lines, "")

	// Metadata block
	var meta1 []string
	meta1 = append(meta1, "**类型**："+zentao.KindLabel(c.Kind))
	if c.Status != "" {
		meta1 = append(meta1, "**状态**："+zentao.StatusLabel(c.Status))
	}
	if c.Pri != nil && *c.Pri > 0 {
		meta1 = append(meta1, fmt.Sprintf("**优先级**：P%d", *c.Pri))
	}
	if c.Severity != nil && *c.Severity > 0 {
		meta1 = append(meta1, fmt.Sprintf("**严重程度**：%d", *c.Severity))
	}
	if dl := strings.TrimSpace(c.Deadline); dl != "" && !strings.HasPrefix(dl, "0000-00-00") {
		meta1 = append(meta1, "**截止**："+dl)
	}
	lines = append(lines, "- "+strings.Join(meta1, " | "))

	if belong := c.BelongingSummary(); belong != "" {
		lines = append(lines, "- **归属**："+belong)
	}
	var people []string
	if c.OpenedBy != "" {
		people = append(people, "**创建人**："+c.OpenedBy)
	}
	if c.AssignedTo != "" {
		people = append(people, "**指派给**："+c.AssignedTo)
	}
	if c.URL != "" {
		people = append(people, "**链接**："+c.URL)
	}
	if len(people) > 0 {
		lines = append(lines, "- "+strings.Join(people, " | "))
	}
	if c.Estimate != nil || c.Consumed != nil || c.Left != nil {
		var hrs []string
		if c.Estimate != nil {
			hrs = append(hrs, fmt.Sprintf("预计 %.1fh", *c.Estimate))
		}
		if c.Consumed != nil {
			hrs = append(hrs, fmt.Sprintf("已耗 %.1fh", *c.Consumed))
		}
		if c.Left != nil {
			hrs = append(hrs, fmt.Sprintf("剩余 %.1fh", *c.Left))
		}
		lines = append(lines, "- **工时**："+strings.Join(hrs, " / "))
	}

	// Description / Repro steps
	rawDesc := card.DescBrief
	if detail != nil && strings.TrimSpace(detail.Desc) != "" {
		rawDesc = detail.Desc
	}
	desc := zentao.StripImageMarkers(rawDesc)
	if desc != "" {
		lines = append(lines, "")
		if c.Kind == zentao.KindBug {
			lines = append(lines, "### 重现步骤/描述")
		} else {
			lines = append(lines, "### 描述")
		}
		lines = append(lines, desc)
	}

	// Recent actions timeline
	if includeActions && detail != nil {
		if actMD := ActionsToMarkdown(detail.Actions); actMD != "" {
			lines = append(lines, "")
			lines = append(lines, actMD)
		}
	}

	return strings.Join(lines, "\n")
}

func visibleActions(actions []zentao.Action) (all []zentao.Action, shown []zentao.Action) {
	for _, a := range actions {
		if a.Desc != "" || a.Comment != "" || len(a.History) > 0 {
			all = append(all, a)
		}
	}
	if len(all) > MaxActions {
		shown = all[len(all)-MaxActions:]
	} else {
		shown = all
	}
	return all, shown
}

func shortActDate(s string) string {
	t := strings.ReplaceAll(strings.TrimSpace(s), "T", " ")
	if len(t) >= 16 && t[4] == '-' && t[7] == '-' && t[10] == ' ' && t[13] == ':' {
		return t[:16]
	}
	return t
}

// ActionsToMarkdown formats ZenTao v1 actions into a readable Markdown timeline section.
func ActionsToMarkdown(actions []zentao.Action) string {
	all, shown := visibleActions(actions)
	if len(shown) == 0 {
		return ""
	}
	header := fmt.Sprintf("### 最近动态（%d 条）", len(all))
	if len(shown) < len(all) {
		header = fmt.Sprintf("### 最近动态（最近 %d 条，共 %d 条）", len(shown), len(all))
	}
	lines := []string{header}
	for _, a := range shown {
		when := shortActDate(a.Date)
		head := strings.TrimSpace(a.Desc)
		if head == "" {
			head = strings.TrimSpace(a.Actor)
		}
		if head == "" {
			head = "（动态）"
		}
		if when != "" {
			lines = append(lines, "- "+when+" "+head)
		} else {
			lines = append(lines, "- "+head)
		}
		if cmt := zentao.StripImageMarkers(a.Comment); cmt != "" {
			cl := strings.Split(cmt, "\n")
			lines = append(lines, "  - 备注："+cl[0])
			for _, sub := range cl[1:] {
				lines = append(lines, "    "+sub)
			}
		}
		for _, h := range a.History {
			if h.Field == "" {
				continue
			}
			if h.Old != "" {
				lines = append(lines, fmt.Sprintf("  - %s：%s → %s", h.Field, h.Old, h.New))
			} else {
				lines = append(lines, fmt.Sprintf("  - %s：%s", h.Field, h.New))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func savePromptFile(dir string, cards []zentao.Card, content string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ts := now.Format("20060102_150405")
	var name string
	if len(cards) == 1 {
		name = fmt.Sprintf("%s_%s-%d.md", ts, cards[0].Kind, cards[0].ID)
	} else {
		name = fmt.Sprintf("%s_batch-%d.md", ts, len(cards))
	}
	dest := filepath.Join(dir, name)
	if err := os.WriteFile(dest, []byte(content), 0o600); err != nil {
		return "", err
	}
	prunePromptDir(dir, MaxArchivedPrompts)
	return dest, nil
}

func prunePromptDir(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, old := range names[:len(names)-keep] {
		_ = os.Remove(filepath.Join(dir, old))
	}
}
