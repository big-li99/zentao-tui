package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/big-li99/zentao-tui/internal/zentao"
)

type accountModalMode int

const (
	acctModeList accountModalMode = iota
	acctModeAdd
	acctModeRename
)

type accountModal struct {
	open     bool
	mode     accountModalMode
	cursor   int
	accounts []zentao.AccountSummary
	activeID string

	// Add account form inputs
	urlInput   textinput.Model
	userInput  textinput.Model
	passInput  textinput.Model
	aliasInput textinput.Model
	focusField int

	// Rename input
	renameInput textinput.Model
	renameID    string
	errMsg      string
}

func newAccountModal() accountModal {
	urlIn := textinput.New()
	urlIn.Placeholder = "http://zentao.example.com:8090"
	urlIn.Width = 44

	userIn := textinput.New()
	userIn.Placeholder = "禅道账号"
	userIn.Width = 44

	passIn := textinput.New()
	passIn.Placeholder = "密码"
	passIn.EchoMode = textinput.EchoPassword
	passIn.Width = 44

	aliasIn := textinput.New()
	aliasIn.Placeholder = "别名（可选，如：公司主禅道）"
	aliasIn.Width = 44

	renIn := textinput.New()
	renIn.Placeholder = "输入新别名（留空清除）"
	renIn.Width = 36

	return accountModal{
		urlInput:    urlIn,
		userInput:   userIn,
		passInput:   passIn,
		aliasInput:  aliasIn,
		renameInput: renIn,
	}
}

func (m *accountModal) openList(accounts []zentao.AccountSummary, activeID string) {
	m.open = true
	m.accounts = accounts
	m.activeID = activeID
	m.errMsg = ""
	m.cursor = 0
	for i, a := range accounts {
		if a.ID == activeID {
			m.cursor = i
			break
		}
	}
	if len(accounts) == 0 {
		m.startAdd()
	} else {
		m.mode = acctModeList
	}
}

func (m *accountModal) startAdd() {
	m.mode = acctModeAdd
	m.focusField = 0
	m.errMsg = ""
	m.urlInput.SetValue("")
	m.userInput.SetValue("")
	m.passInput.SetValue("")
	m.aliasInput.SetValue("")
	m.syncAddFocus()
}

func (m *accountModal) startRename(a zentao.AccountSummary) {
	m.mode = acctModeRename
	m.renameID = a.ID
	m.errMsg = ""
	m.renameInput.SetValue(a.Alias)
	m.renameInput.Focus()
	m.renameInput.CursorEnd()
}

func (m *accountModal) syncAddFocus() {
	inputs := []*textinput.Model{&m.urlInput, &m.userInput, &m.passInput, &m.aliasInput}
	for i, in := range inputs {
		if i == m.focusField {
			in.Focus()
		} else {
			in.Blur()
		}
	}
}

func (m *accountModal) updateAddInputs(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.focusField {
	case 0:
		m.urlInput, cmd = m.urlInput.Update(msg)
	case 1:
		m.userInput, cmd = m.userInput.Update(msg)
	case 2:
		m.passInput, cmd = m.passInput.Update(msg)
	case 3:
		m.aliasInput, cmd = m.aliasInput.Update(msg)
	}
	return cmd
}

func (m *accountModal) render(width int) string {
	boxW := minInt(64, maxInt(44, width-8))
	var b strings.Builder

	switch m.mode {
	case acctModeList:
		b.WriteString(styleSection.Render("禅道账号管理"))
		b.WriteString("\n\n")
		if len(m.accounts) == 0 {
			b.WriteString(styleMuted.Render("暂无已保存账号。按 n 新增登录，或按 D 从 dsh-zentao-panel 导入。"))
		} else {
			for i, a := range m.accounts {
				cursor := "  "
				if i == m.cursor {
					cursor = "▸ "
				}
				active := " "
				if a.ID == m.activeID {
					active = "●"
				}
				status := styleMuted.Render("未登录")
				if a.LoggedIn {
					status = styleSuccess.Render("已连")
				}
				line := fmt.Sprintf("%s%s %s  %s", cursor, active, truncWidth(a.DisplayName(), boxW-18), status)
				if i == m.cursor {
					b.WriteString(styleRowSelected.Render(line))
				} else {
					b.WriteString(line)
				}
				b.WriteString("\n")
				sub := fmt.Sprintf("     %s · %s", a.Account, truncWidth(a.BaseURL, boxW-14))
				b.WriteString(styleMuted.Render(sub))
				b.WriteString("\n")
			}
		}
		if m.errMsg != "" {
			b.WriteString("\n" + styleDanger.Render(m.errMsg) + "\n")
		}
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("Enter 切换 · n 新增 · r 改别名 · d 删除 · D 导入DSH · Esc 关闭"))

	case acctModeAdd:
		b.WriteString(styleSection.Render("新增 / 登录禅道账号"))
		b.WriteString("\n\n")
		b.WriteString("禅道地址：\n" + m.urlInput.View() + "\n\n")
		b.WriteString("账号：\n" + m.userInput.View() + "\n\n")
		b.WriteString("密码：\n" + m.passInput.View() + "\n\n")
		b.WriteString("别名（可选）：\n" + m.aliasInput.View() + "\n")
		if m.errMsg != "" {
			b.WriteString("\n" + styleDanger.Render(m.errMsg) + "\n")
		}
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("Tab/↑↓ 切换输入框 · Enter 提交登录 · Esc 返回"))

	case acctModeRename:
		b.WriteString(styleSection.Render("修改账号别名"))
		b.WriteString("\n\n")
		b.WriteString(m.renameInput.View() + "\n")
		if m.errMsg != "" {
			b.WriteString("\n" + styleDanger.Render(m.errMsg) + "\n")
		}
		b.WriteString("\n")
		b.WriteString(styleMuted.Render("Enter 保存 · Esc 取消"))
	}

	return styleModalBox.Width(boxW).Render(lipgloss.NewStyle().Render(b.String()))
}
