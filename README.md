<div align="center">

# zentao-tui (`zt`)

**把禅道「指派给我」搬进终端：挑活、带图生成提示词、一键直灌 Rex 里的 Claude Code。**

[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Bubble Tea](https://img.shields.io/badge/TUI-Bubble%20Tea-FF75B5)](https://github.com/charmbracelet/bubbletea)
[![Rex](https://img.shields.io/badge/Terminal-Rex-6366F1)](https://www.superlogical.com/rex/docs)
[![Claude Code](https://img.shields.io/badge/Agent-Claude%20Code-D97706)](https://docs.anthropic.com/en/docs/claude-code)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[为什么用它](#为什么用它) · [界面预览](#界面预览) · [工作原理](#工作原理) · [核心功能](#核心功能) · [安装](#安装) · [使用与快捷键](#使用与快捷键) · [CLI 子命令](#cli-子命令) · [数据与隐私](#数据与隐私) · [开发](#开发)

</div>

---

平时用 Claude Code 处理禅道上的 Bug / 任务，最烦人的循环往往是：
打开浏览器找禅道 → 复制描述和同事备注 → 右键另存截图 → 切回终端贴给 Claude → 修完再切回浏览器关单。

**`zt`（`zentao-tui`）** 是一个单二进制、毫秒级启动的 Go TUI 工作台，专为 **Rex + Claude Code** 日常终端工作流打造：
在 Claude 旁边开一个分屏（或独立 Tab），挑一条（或多条）禅道事项，按一下回车或 `I`，描述、最近动态和截图就自动打包送进目标 Claude Code 会话。

> [!NOTE]
> **严格只读**：`zt` 不调用任何禅道写接口，避免误操作。任务完成 / Bug 解决 / 需求关闭仍由你按 `O` 一键打开禅道操作页亲手确认提交。

---

## 为什么用它

- **零手抄，一条活就是一份完整上下文**：标题、状态/优先级/归属、完整描述、最近 30 条动态备注与字段变更，一次组装成结构化 Markdown。
- **终端里也能让 Claude 看懂禅道截图**：自动用登录态把描述和备注里的内联截图下载到本地缓存目录，在提示词中附带本地绝对路径并引导 Claude Code 用 `Read` 工具直接看图。
- **深度感知 Rex，不打断心流**：自动扫描所有 Rex session，精准识别运行中的 Claude Code pane、对应项目目录 `cwd` 以及终端 `bracketed_paste`（mode 2004）状态——既能直接往已有会话灌草稿/发送，也能在 Rex 里一键新开 split / tab 启动全新的 `claude`（支持 `--permission-mode plan`）。
- **宽窄屏自适应，毫秒级秒开**：基于 Bubble Tea 的原生单二进制，alt-screen 零闪烁、中文宽字符精准截断；宽屏左右双栏，作为 Rex 侧边 35% 窄分屏时自动切单栏；本机缓存快照秒开，后台静默同步。
- **与 `dsh-zentao-panel` 无缝衔接**：1:1 复刻 [dsh-zentao-panel](https://github.com/big-li99/dsh-zentao-panel) 经过真机验证的 ZenTao 18.x 协议；若本机已有 `~/.dsh/zentao-panel/config.json`，首次启动自动只读导入多账号，零配置开箱即用。

---

## 界面预览

```text
 禅道 TUI   ● 公司禅道 21:30   Rex: 3 Claude
 [1全部(12)]  2任务(5)  3Bug(6)  4需求(1)   排序:智能排序

╭────────────────────────────────────────────╮╭────────────────────────────────────────────────────╮
│ ▸ Bug  #202  导出Excel错乱  ★ P1 逾期2天   ││ Bug  #202  导出 Excel 时日期格式错乱               │
│   任务 #101  账单接口超时   ⚡ P2 今天     ││ ────────────────────────────────────────────────── │
│   Bug  #198  审批驳回未清缓存      明天    ││ 状态: 激活 · 优先级: P1 · 严重程度: 2 · 逾期2天    │
│   需求 #8    批量导出凭证          01-05   ││ 归属: 示例项目系统 · 第二批迭代 · 导出模块         │
│   任务 #95   补齐对账单单元测试            ││ ⚡ 已派发 (12-29 21:15) -> demo-app [按 g 跳转]    │
│                                            ││                                                    │
│                                            ││ 重现步骤 / 描述                                    │
│                                            ││ 1. 进入账单列表页，勾选 3 条记录点击导出           │
│                                            ││ 2. 打开生成的 xlsx，创建时间显示为 1970-01-01      │
│                                            ││                                                    │
│                                            ││ [图片] 含 2 张截图（注入时自动落盘供 Claude Read） │
│                                            ││                                                    │
│                                            ││ 最近动态                                           │
│                                            ││ • 12-28 14:20 由 张三 添加备注。                   │
│                                            ││   备注: 测试库可稳定复现，见附件截图               │
╰────────────────────────────────────────────╯╰────────────────────────────────────────────────────╯
 Enter/i 注入Claude · I 极速注入 · Space 多选 · / 搜索 · f 筛选 · y 复制 · g 跳Pane · O 闭环页
```

> 终端宽度 `< 100` 列（例如 `rex split --ratio 35 -- zt` 侧边栏模式）时，自动切换为紧凑单栏视图，按 `l`/`Enter` 进详情、`Esc`/`h` 返回。

---

## 工作原理

```mermaid
flowchart LR
    ZT["禅道 18.x\n(my-work + v1 详情 + 图片)"] -->|登录态 Cookie\n会话过期静默重登| CORE["zentao-tui (zt)\n本地缓存 · HTML清洗 · 截图落盘"]
    CORE -->|智能混合 Payload\n≤16KB Bracketed Paste\n>16KB 自动切 .md 引用| REX["Rex CLI 联动\n自动识别 Claude pane & cwd"]
    REX -->|模式 1：注入已有会话| P1["运行中的 Claude Code\n(仅填草稿 / 自动回车)"]
    REX -->|模式 2：新开分屏/Tab| P2["新启动 claude\n(可选 cwd & --permission-mode plan)"]
    CORE -. 无 Rex 自动降级 .-> CLIP["macOS 剪贴板 (pbcopy)"]
```

---

## 核心功能

### 1. Rex × Claude Code 双模式注入

- **智能识别运行中的 Claude Code**：并发查询全部 Rex session 与终端 block 的 `process`、`title`、`modes`，自动识别运行中的 `claude` 及其工作目录 `cwd`，同 session 置顶展示，且自动排除 `zt` 自身所在的 `REX_BLOCK`。
- **智能混合传输（防误触回车）**：
  - 探测目标终端是否开启了 **Bracketed Paste（DEC mode 2004）**；
  - 常规内容（`≤ 16KB`）包裹 `\x1b[200~ ... \x1b[201~` 直接贴入 Claude 输入框，零额外工具调用；
  - 内容超长（`> 16KB`）、手动勾选「文件引用模式」或目标未开启 mode 2004 时，自动改为发送单行精简指令引用已归档的 `.md` 文件路径，杜绝多行提前换行提交。
- **新开 Rex 分屏 / Tab 启动 Claude**：支持右侧分屏 / 下方分屏 / 新建 Tab、从已有 Rex 会话自动汇总项目目录 `cwd`（也可手输）、一键开启 `--permission-mode plan`，并支持「直接发送」或「等 Claude 就绪后填入草稿」。
- **一键极速注入（`I`）**：记住上次成功下发的目标 pane、模式、目录与指令偏好；选中任务直接按 `I` 跳过弹层一键注入。

### 2. 结构化提示词与截图自动落盘

- **完整上下文打包**：自动拉取 v1 富详情，合并标题、元信息、归属（项目 / 产品 / 执行 / 模块）、工时、完整描述 / 重现步骤与最近动态（最多 30 条）。
- **截图真正可见**：自动用禅道登录态下载描述及备注中的截图至 `~/.config/zentao-tui/cache/images/`（带同源 + 路径白名单防 SSRF、魔数校验、本地磁盘缓存与 7 天 / 100MB LRU 自动清理），在提示词末尾生成本地绝对路径清单提示 Claude 使用 `Read` 查看。
- **多选批量 & 预设模板 & `$EDITOR` 编辑**：`Space` 跨分类多选批量合并；内置 4 套常用处理要求预设（支持增删，最多 12 条）；下发前可按 `p` 预览完整 Markdown，按 `e` 调 `$EDITOR` 微调。

### 3. 高效列表、缓存与闭环追踪

- **缓存秒开 + 离线兜底**：启动先加载本机上次快照，同时后台静默刷新；断网或离开公司内网时仍可浏览上次缓存。
- **智能排序与检索**：默认按「未完结 > 逾期 > 标星 > 临期(≤3天) > 有截止 > 优先级」排序；`/` 支持多关键词空格与匹配（标题、`#ID`、状态、创建人、指派人、归属）。
- **轻量派发追踪**：记录每条任务最近关联的 Rex pane，详情页显示派发状态，按 `g` 一键切焦点跳回对应 Claude 会话；按 `o` 打开禅道详情页，按 `O` 直达禅道 `task-finish` / `bug-resolve` / `story-close` 闭环页。

---

## 安装

**环境要求**：macOS（其他 Unix 系统支持剪贴板降级）、Go 1.26+；如需联动 Rex，需已安装 [Rex CLI](https://www.superlogical.com/rex/docs)。

### 方式一：`go install`（推荐）

```bash
go install github.com/big-li99/zentao-tui/cmd/zt@latest
```

### 方式二：源码构建并安装到 `~/.local/bin`

```bash
git clone https://github.com/big-li99/zentao-tui.git
cd zentao-tui
make install   # 生成 ~/.local/bin/zt 与软链 ~/.local/bin/zentao-tui
```

### 首次运行

```bash
zt
```

- 如果本机已使用过 [dsh-zentao-panel](https://github.com/big-li99/dsh-zentao-panel)，首次启动会**自动从 `~/.dsh/zentao-panel/config.json` 导入全部账号**，直接进入列表。
- 否则会自动弹出登录框，填写禅道地址（如 `http://zentao.example.com:8090`）、账号、密码与可选别名即可登录（30 天免登，会话超时自动静默重登）。

---

## 使用与快捷键

推荐在 Rex 的 Claude Code 旁边用侧边分屏打开：

```bash
rex split --split=left --ratio 35 -- zt
```

### 主界面快捷键

| 分类 | 快捷键 | 说明 |
| :--- | :--- | :--- |
| **浏览与布局** | `j` / `k` 或 `↑` / `↓` | 上下移动列表 / 滚动详情（支持鼠标滚轮） |
| | `Tab` / `h` / `l` | 切换列表与详情焦点（窄屏模式下进入/退出详情） |
| | `1` `2` `3` `4` | 切换分类：全部 / 任务 / Bug / 需求 |
| | `/` | 实时搜索（空格分隔多词与匹配） |
| | `f` / `s` | 循环快捷筛选（全部/逾期/今天/已派发/标星） / 切换排序 |
| **选择与注入** | `Space` / `c` | 多选勾选当前卡片（用于批量合并提示词） / 清空多选 |
| | `Enter` 或 `i` | 打开「注入到 Claude Code」派发弹层 |
| | `I` | ⚡ **极速注入**（沿用上次目标与偏好一键发送） |
| | `y` | 生成并复制完整 Markdown 提示词（含截图路径）到剪贴板 |
| **联动与闭环** | `g` | 跳转焦点到该任务上次关联的 Rex pane |
| | `o` / `O` | 浏览器打开禅道详情页 / 打开「完成·解决·关闭」闭环页 |
| **整理与系统** | `m` / `x` / `X` | 本地标星关注 / 本地隐藏 / 切换显示隐藏项 |
| | `r` / `a` | 强制刷新禅道与 Rex 状态 / 多账号切换、改别名与登录 |
| | `?` / `q` | 快捷键帮助 / 退出 |

### 派发弹层快捷键

| 快捷键 | 说明 |
| :--- | :--- |
| `1` / `2` / `3` | 切换目标模式：注入已有 Claude / 新开 Rex Pane / 仅复制剪贴板 |
| `Tab` / `Shift+Tab` | 在目标选择、预设模板、附加指令、下发选项之间切换 |
| `t` / `R` | 显示全部终端 pane（含普通 shell） / 重新扫描 Rex pane |
| `+` / `d` | 将当前附加指令存为新预设 / 删除当前选中的预设 |
| `p` / `e` | 预览完整 Markdown 提示词 / 调用 `$EDITOR` 编辑提示词 |
| `Enter` / `Ctrl+S` | 确认执行注入 |

---

## CLI 子命令

除了交互式 TUI，`zt` 还提供非交互子命令，方便配合脚本或 Rex 自定义快捷键调用：

```bash
# 列出指派给我的任务 / Bug / 需求
zt ls
zt ls --kind bug --json

# 探测当前 Rex 中所有终端 pane（高亮运行中的 Claude Code 与 cwd）
zt panes
zt panes --json

# 拉取指定条目完整详情 + 下载截图，输出或复制结构化提示词
zt prompt bug 202 --copy
zt prompt task 101 --instr "先分析改动范围，不要改代码"

# 跳过 TUI，直接注入到运行中的 Claude Code pane
zt inject bug 202 --instr "仅定位根因，先不要改代码"
zt inject bug 202 --block <block-id> --draft --file-ref

# 直接在 Rex 新开右分屏以 Plan 模式启动 Claude 处理指定任务
zt inject task 101 --new-split right --cwd /path/to/repo --plan
```

---

## 数据与隐私

所有数据仅保存在本机 `~/.config/zentao-tui/`（可通过环境变量 `ZENTAO_TUI_HOME` 自定义），**不上传任何第三方服务**：

```text
~/.config/zentao-tui/
├── config.json        # 多账号凭据与 30 天免登 cookie（权限 0600，不进 git）
├── state.json         # 本机列表快照、派发记录、标星/隐藏、指令预设与上次偏好（0600）
├── prompts/           # 每次生成的提示词 Markdown 归档（自动保留最近 100 份）
└── cache/images/      # 按账号隔离的禅道截图本地缓存（7 天过期 + 100MB LRU 自动清理，删账号同步清除）
```

> 首次自动导入 `~/.dsh/zentao-panel/config.json` 为**纯只读**操作，绝不修改或影响 DSH 的配置与登录态。

---

## 兼容性与开发

- **禅道兼容性**：面向 ZenTao 18.x 开源版（PATH_INFO 路由，实测 18.13），采用网页登录协议 + `/my-work-{task,bug,story}.json` + `/api.php/v1/{tasks,bugs,stories}/{id}` + `/file-read-*`，不依赖 RESTful v2。
- **离线验证**：全部协议回归、DSH 导入、提示词组装与 Rex 探测/注入测试均可离线运行（无需连接内网禅道或真实 Rex）：

```bash
make test     # go test -v -race ./...
make build    # 编译 ./bin/zt
make install  # 安装到 ~/.local/bin/zt 与 zentao-tui
```

### 目录结构

```text
cmd/zt/               CLI 入口（TUI + ls / prompt / inject / panes）
internal/zentao/      禅道 18.x HTTP 客户端、HTML 解析、多账号服务与离线协议测试
internal/store/       config.json (0600)、DSH 自动导入器与本地状态持久化
internal/prompt/      结构化 Markdown 构建、并发截图下载与智能混合 Payload
internal/rex/         Rex pane/Claude 探测、Bracketed Paste 注入与新开会话控制
internal/tui/         Bubble Tea 响应式双栏界面、派发弹层与多账号管理
```

## 许可证

[MIT](LICENSE)
