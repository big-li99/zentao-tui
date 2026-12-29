# zentao-tui (`zt`)

禅道「指派给我」终端 TUI 工作台，一键生成包含描述、最近动态与本地截图路径的结构化提示词，并深度联动 **Rex** 与 **Claude Code**。

## 核心特性

- **零配置自动接入**：1:1 复刻 [dsh-zentao-panel](https://github.com/big-li99/dsh-zentao-panel) 的 ZenTao 18.x 协议（30 天免登 cookie + 会话过期静默重登 + 多账号管理）；独立配置在 `~/.config/zentao-tui/config.json`（`0600`），首次启动自动从 `~/.dsh/zentao-panel/config.json` 导入账号。
- **Rex + Claude Code 双模式联动**：
  - **注入已有 Claude Code pane**：自动扫描全部 Rex session 的终端进程与项目 `cwd`，精准识别 Claude Code 与 `bracketed_paste`（mode 2004）状态；智能混合传输（常规走 Bracketed Paste 直贴输入区，超长 `>16KB` 或显式切换走 `.md` 文件引用），支持仅填草稿或自动回车发送。
  - **新开 Rex split / tab 启动 Claude Code**：可选右分屏 / 下分屏 / 新建 Tab、项目目录 `cwd` 与 `--permission-mode plan`。
  - **无 Rex 自动降级**：支持复制到 macOS 剪贴板（`pbcopy`）。
- **截图自动可见**：自动用登录态下载描述与最近动态里的内联截图到本地缓存目录，在提示词中附绝对路径引导 Claude Code 使用 `Read` 查看。
- **响应式双栏 TUI**：宽屏左右双栏，窄分屏（`<100` 列）自动切单栏；支持多选批量合并、指令模板预设、`$EDITOR` 微调、极速注入（`I`）、本地缓存秒开与派发 pane 跳转（`g`）。

## 安装与开发

```bash
make test     # 运行全部离线单元测试（-race）
make install  # 编译安装到 ~/.local/bin/zt 与 ~/.local/bin/zentao-tui
```

## 常用命令

```bash
zt                                              # 启动交互式 TUI
zt ls                                           # 列出指派给我的禅道项
zt panes                                        # 查看 Rex 中的终端与 Claude Code pane
zt prompt bug 202 --copy                        # 生成提示词（含截图路径）并复制
zt inject bug 202 --instr "仅定位原因"            # 直接注入运行中的 Claude Code pane
zt inject task 101 --new-split right --plan     # 新开 Rex 右分屏以 Plan 模式启动 Claude
```
