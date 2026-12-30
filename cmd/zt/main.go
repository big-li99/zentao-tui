package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/big-li99/zentao-tui/internal/prompt"
	"github.com/big-li99/zentao-tui/internal/rex"
	"github.com/big-li99/zentao-tui/internal/store"
	"github.com/big-li99/zentao-tui/internal/tui"
	"github.com/big-li99/zentao-tui/internal/zentao"
)

const version = "0.1.0"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "ls", "list":
			exitIfErr(runList(os.Args[2:]))
			return
		case "prompt":
			exitIfErr(runPrompt(os.Args[2:]))
			return
		case "inject":
			exitIfErr(runInject(os.Args[2:]))
			return
		case "version", "-v", "--version":
			fmt.Printf("zentao-tui (zt) %s\n", version)
			return
		case "help", "-h", "--help":
			printUsage()
			return
		}
	}
	exitIfErr(runTUI())
}

func exitIfErr(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "错误：%v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`zentao-tui (zt) — 禅道任务 TUI 面板 & Rex / Claude Code 提示词注入工具

用法：
  zt                                       启动交互式 TUI 面板
  zt ls [--kind task|bug|story] [--json]   列出指派给我的禅道事项
  zt prompt <kind> <id> [flags]            生成结构化 Markdown 提示词（自动下载截图）
  zt inject <kind> <id> [flags]            新开 Rex pane 启动 Claude Code 处理指定禅道项
  zt version                               打印版本信息

常用示例：
  zt prompt bug 202 --copy
  zt inject bug 202 --instr "仅定位原因，先别改代码"
  zt inject task 101 --layout right --cwd /path/to/repo --plan
`)
}

func bootstrap() (*zentao.Service, *store.AppState, *rex.Client, int, error) {
	cfg, imported, err := store.LoadOrImportConfig()
	if err != nil {
		return nil, nil, nil, 0, fmt.Errorf("读取配置失败：%w", err)
	}
	st, err := store.LoadState()
	if err != nil {
		st = &store.AppState{}
	}
	svc := zentao.NewService(zentao.ServiceOptions{
		OnSave: func(accounts []zentao.AccountRecord, activeID string) error {
			return store.SaveConfig(accounts, activeID)
		},
	})
	svc.LoadAccounts(cfg.Accounts, cfg.ActiveID)
	rexClient := rex.NewClient(nil)
	return svc, st, rexClient, imported, nil
}

func runTUI() error {
	svc, st, rexClient, imported, err := bootstrap()
	if err != nil {
		return err
	}
	app := tui.NewApp(svc, st, rexClient, imported)
	p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err = p.Run()
	return err
}

func runList(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	kindFilter := fs.String("kind", "", "按分类过滤：task|bug|story")
	asJSON := fs.Bool("json", false, "以 JSON 格式输出")
	_ = fs.Parse(args)

	svc, _, _, imported, err := bootstrap()
	if err != nil {
		return err
	}
	if imported > 0 && !*asJSON {
		fmt.Fprintf(os.Stderr, "已从 dsh-zentao-panel 自动导入 %d 个账号。\n", imported)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cards, _, _, err := svc.FetchMine(ctx, true)
	if err != nil {
		return err
	}
	if *kindFilter != "" {
		k, ok := zentao.ParseKind(*kindFilter)
		if !ok {
			return fmt.Errorf("无效分类 %q（支持 task|bug|story）", *kindFilter)
		}
		var out []zentao.Card
		for _, c := range cards {
			if c.Kind == k {
				out = append(out, c)
			}
		}
		cards = out
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(cards)
	}
	for _, c := range cards {
		dl := ""
		if c.Deadline != "" && !strings.HasPrefix(c.Deadline, "0000-00-00") {
			dl = " [" + c.Deadline + "]"
		}
		fmt.Printf("%-4s #%-5d [%-6s] %s%s\n", zentao.KindLabel(c.Kind), c.ID, zentao.StatusLabel(c.Status), c.Title, dl)
	}
	return nil
}

func parseKindAndID(args []string) (zentao.Kind, int, error) {
	if len(args) < 2 {
		return "", 0, fmt.Errorf("需要参数：<kind> <id>，例如：bug 202")
	}
	k, ok := zentao.ParseKind(args[0])
	if !ok {
		return "", 0, fmt.Errorf("无效分类 %q（支持 task|bug|story）", args[0])
	}
	id, err := strconv.Atoi(strings.TrimPrefix(args[1], "#"))
	if err != nil || id <= 0 {
		return "", 0, fmt.Errorf("无效 ID %q", args[1])
	}
	return k, id, nil
}

func runPrompt(args []string) error {
	fs := flag.NewFlagSet("prompt", flag.ExitOnError)
	instr := fs.String("instr", "", "附加处理要求（拼到 ## 处理要求）")
	noActions := fs.Bool("no-actions", false, "不包含最近动态时间线")
	noImages := fs.Bool("no-images", false, "不下载截图")
	copyClip := fs.Bool("copy", false, "同时复制到剪贴板")
	_ = fs.Parse(args)

	kind, id, err := parseKindAndID(fs.Args())
	if err != nil {
		return err
	}
	svc, _, _, _, err := bootstrap()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Seed card stub; builder fetches complete v1 detail.
	card := zentao.Card{Kind: kind, ID: id}
	if acct := svc.ActiveAccount(); acct != nil {
		card.URL = zentao.ViewURL(acct.BaseURL, kind, id)
		card.CloseURL = zentao.FinishURL(acct.BaseURL, kind, id)
	}
	b := prompt.NewBuilder(svc)
	res, err := b.Build(ctx, []zentao.Card{card}, nil, prompt.BuildOptions{
		IncludeActions: !*noActions,
		DownloadImages: !*noImages,
		Instruction:    *instr,
		ImageCacheDir:  store.ImageCacheDir(),
		PromptsDir:     store.PromptsDir(),
	})
	if err != nil {
		return err
	}
	if *copyClip {
		if err := rex.CopyToClipboard(ctx, nil, res.Markdown); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "✓ 已复制到剪贴板（归档：%s）\n", res.PromptFile)
	}
	fmt.Print(res.Markdown)
	for _, w := range res.Warnings {
		fmt.Fprintf(os.Stderr, "警告：%s\n", w)
	}
	return nil
}

func runInject(args []string) error {
	fs := flag.NewFlagSet("inject", flag.ExitOnError)
	layout := fs.String("layout", "right", "新开 Rex pane 布局：right|below|tab")
	newSplit := fs.String("new-split", "", "同 --layout（兼容旧参数）")
	sessionID := fs.String("session", "", "目标 Rex session ID（留空使用当前会话）")
	cwd := fs.String("cwd", "", "新开 Claude 会话的工作目录（留空使用当前目录）")
	planMode := fs.Bool("plan", false, "新开 Claude 会话时启用 --permission-mode plan")
	draft := fs.Bool("draft", false, "仅填草稿，不自动按回车发送")
	fileRef := fs.Bool("file-ref", false, "强制使用 .md 文件引用模式")
	noFocus := fs.Bool("no-focus", false, "启动后不切换焦点")
	instr := fs.String("instr", "", "附加处理要求")
	_ = fs.Parse(args)

	effLayout := strings.TrimSpace(*layout)
	if v := strings.TrimSpace(*newSplit); v != "" {
		effLayout = v
	}
	switch effLayout {
	case "right", "below", "tab":
	default:
		return fmt.Errorf("无效布局 %q（支持 right|below|tab）", effLayout)
	}

	kind, id, err := parseKindAndID(fs.Args())
	if err != nil {
		return err
	}
	svc, _, rexClient, _, err := bootstrap()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	card := zentao.Card{Kind: kind, ID: id}
	if acct := svc.ActiveAccount(); acct != nil {
		card.URL = zentao.ViewURL(acct.BaseURL, kind, id)
		card.CloseURL = zentao.FinishURL(acct.BaseURL, kind, id)
	}
	b := prompt.NewBuilder(svc)
	res, err := b.Build(ctx, []zentao.Card{card}, nil, prompt.BuildOptions{
		IncludeActions: true,
		DownloadImages: true,
		Instruction:    *instr,
		ImageCacheDir:  store.ImageCacheDir(),
		PromptsDir:     store.PromptsDir(),
		ForceFileRef:   *fileRef,
	})
	if err != nil {
		return err
	}

	dir := strings.TrimSpace(*cwd)
	if dir == "" {
		dir, _ = os.Getwd()
	}
	spawnRes, err := rexClient.SpawnNew(ctx, rex.SpawnOptions{
		Layout:       effLayout,
		SessionID:    strings.TrimSpace(*sessionID),
		Cwd:          dir,
		Label:        fmt.Sprintf("claude #%d", id),
		PlanMode:     *planMode,
		AutoEnter:    !*draft,
		PromptFile:   res.PromptFile,
		Text:         res.Markdown,
		FileRefText:  res.FileRefText,
		ForceFileRef: res.UsedFileRef,
		FocusAfter:   !*noFocus,
	})
	if err != nil {
		return err
	}
	if *draft {
		fmt.Printf("✓ 已在 Rex (%s) 启动 Claude Code 并填入草稿（block: %s, bracketed=%v, fileRef=%v）\n",
			effLayout, spawnRes.BlockID, spawnRes.UsedBracketedPaste, spawnRes.UsedFileRef)
	} else {
		fmt.Printf("✓ 已在 Rex (%s) 启动 Claude Code（block: %s）\n", effLayout, spawnRes.BlockID)
	}
	return nil
}
