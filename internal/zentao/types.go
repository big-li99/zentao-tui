package zentao

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// Kind represents a ZenTao work item category.
type Kind string

const (
	KindTask  Kind = "task"
	KindBug   Kind = "bug"
	KindStory Kind = "story"
)

// KindOrder defines the canonical display order for categories.
var KindOrder = []Kind{KindTask, KindBug, KindStory}

// KindLabel returns the Chinese display name for a Kind.
func KindLabel(k Kind) string {
	switch k {
	case KindTask:
		return "任务"
	case KindBug:
		return "Bug"
	case KindStory:
		return "需求"
	default:
		return string(k)
	}
}

// ParseKind converts a user string into a valid Kind.
func ParseKind(s string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "task", "tasks", "t", "任务":
		return KindTask, true
	case "bug", "bugs", "b":
		return KindBug, true
	case "story", "stories", "s", "需求":
		return KindStory, true
	default:
		return "", false
	}
}

var statusLabels = map[string]string{
	"wait":      "未开始",
	"doing":     "进行中",
	"done":      "已完成",
	"closed":    "已关闭",
	"cancel":    "已取消",
	"pause":     "已暂停",
	"active":    "激活",
	"resolved":  "已解决",
	"reviewing": "评审中",
	"draft":     "草稿",
	"changed":   "已变更",
	"postponed": "已延期",
}

// StatusLabel returns the Chinese label for a ZenTao status code.
func StatusLabel(status string) string {
	if lbl, ok := statusLabels[status]; ok {
		return lbl
	}
	return status
}

// IsTerminalStatus reports whether a ZenTao status represents a finished/closed item.
func IsTerminalStatus(status string) bool {
	switch status {
	case "done", "closed", "cancel", "resolved":
		return true
	default:
		return false
	}
}

// ImageRef represents an image embedded in a ZenTao description or comment.
type ImageRef struct {
	URL  string `json:"url"`
	Name string `json:"name"`
}

// HistoryItem represents a single field diff inside a ZenTao action.
type HistoryItem struct {
	Field string `json:"field"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

// Action represents one timeline event from ZenTao v1 detail actions.
type Action struct {
	Actor   string        `json:"actor"`
	Action  string        `json:"action"`
	Date    string        `json:"date"`
	Desc    string        `json:"desc"`
	Comment string        `json:"comment"`
	Images  []ImageRef    `json:"images,omitempty"`
	History []HistoryItem `json:"history,omitempty"`
}

// Card is the unified work-item model shared by list and detail views.
type Card struct {
	Kind          Kind       `json:"kind"`
	ID            int        `json:"id"`
	Title         string     `json:"title"`
	Status        string     `json:"status"`
	Pri           *int       `json:"pri,omitempty"`
	Severity      *int       `json:"severity,omitempty"`
	Deadline      string     `json:"deadline,omitempty"`
	AssignedTo    string     `json:"assignedTo,omitempty"`
	OpenedBy      string     `json:"openedBy,omitempty"`
	OpenedDate    string     `json:"openedDate,omitempty"`
	Execution     *int       `json:"execution,omitempty"`
	ExecutionName string     `json:"executionName,omitempty"`
	Project       *int       `json:"project,omitempty"`
	ProjectName   string     `json:"projectName,omitempty"`
	Product       *int       `json:"product,omitempty"`
	ProductName   string     `json:"productName,omitempty"`
	Module        *int       `json:"module,omitempty"`
	ModuleTitle   string     `json:"moduleTitle,omitempty"`
	Estimate      *float64   `json:"estimate,omitempty"`
	Consumed      *float64   `json:"consumed,omitempty"`
	Left          *float64   `json:"left,omitempty"`
	Progress      *float64   `json:"progress,omitempty"`
	StoryID       *int       `json:"storyId,omitempty"`
	StoryTitle    string     `json:"storyTitle,omitempty"`
	FromBug       *int       `json:"fromBug,omitempty"`
	URL           string     `json:"url"`
	CloseURL      string     `json:"closeUrl"`
	DescBrief     string     `json:"descBrief,omitempty"`
	Images        []ImageRef `json:"images,omitempty"`
}

// Key returns the stable composite key such as "bug-202".
func (c Card) Key() string {
	return fmt.Sprintf("%s-%d", c.Kind, c.ID)
}

// BelongingSummary returns a concise attribution line (project/execution/product + module).
func (c Card) BelongingSummary() string {
	var parts []string
	if c.Kind == KindTask {
		if c.ProjectName != "" {
			parts = append(parts, c.ProjectName)
		}
		if c.ExecutionName != "" && c.ExecutionName != c.ProjectName {
			parts = append(parts, c.ExecutionName)
		}
	} else {
		if c.ProductName != "" {
			parts = append(parts, c.ProductName)
		}
		if c.ExecutionName != "" && c.ExecutionName != c.ProductName {
			parts = append(parts, c.ExecutionName)
		}
	}
	if c.ModuleTitle != "" {
		parts = append(parts, c.ModuleTitle)
	}
	return strings.Join(parts, " · ")
}

// DeadlineDays returns days from today (negative = overdue, 0 = today, positive = future).
// ok is false when deadline is empty, zero-date ("0000-00-00"), or invalid.
func (c Card) DeadlineDays(now time.Time) (days int, ok bool) {
	raw := strings.TrimSpace(c.Deadline)
	if len(raw) < 10 || strings.HasPrefix(raw, "0000-00-00") {
		return 0, false
	}
	t, err := time.ParseInLocation("2006-01-02", raw[:10], now.Location())
	if err != nil {
		return 0, false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	diff := int(t.Sub(today).Hours() / 24)
	return diff, true
}

// ViewURL constructs the ZenTao web page URL for viewing an item.
func ViewURL(baseURL string, kind Kind, id int) string {
	base := strings.TrimRight(baseURL, "/")
	switch kind {
	case KindTask:
		return fmt.Sprintf("%s/task-view-%d.html", base, id)
	case KindBug:
		return fmt.Sprintf("%s/bug-view-%d.html", base, id)
	case KindStory:
		return fmt.Sprintf("%s/story-view-%d.html", base, id)
	default:
		return fmt.Sprintf("%s/%s-view-%d.html", base, kind, id)
	}
}

// FinishURL constructs the ZenTao web page URL for finishing/resolving/closing an item.
func FinishURL(baseURL string, kind Kind, id int) string {
	base := strings.TrimRight(baseURL, "/")
	switch kind {
	case KindTask:
		return fmt.Sprintf("%s/task-finish-%d.html", base, id)
	case KindBug:
		return fmt.Sprintf("%s/bug-resolve-%d.html", base, id)
	case KindStory:
		return fmt.Sprintf("%s/story-close-%d.html", base, id)
	default:
		return ViewURL(baseURL, kind, id)
	}
}

// Detail holds rich item details fetched from /api.php/v1/{tasks,bugs,stories}/{id}.
type Detail struct {
	Card
	Desc          string   `json:"desc,omitempty"`
	Actions       []Action `json:"actions,omitempty"`
	Type          string   `json:"type,omitempty"`
	Confirmed     *int     `json:"confirmed,omitempty"`
	ResolvedBuild string   `json:"resolvedBuild,omitempty"`
	Stage         string   `json:"stage,omitempty"`
	EstStarted    string   `json:"estStarted,omitempty"`
}

// CookieEntry represents a persisted cookie value and optional expiry (unix ms).
type CookieEntry struct {
	Value   string `json:"value"`
	Expires int64  `json:"expires,omitempty"`
}

// AccountRecord holds one ZenTao account's credentials and cookie snapshot.
type AccountRecord struct {
	ID       string                 `json:"id"`
	BaseURL  string                 `json:"baseUrl"`
	Account  string                 `json:"account"`
	Alias    string                 `json:"alias"`
	Password string                 `json:"password"` // plaintext in memory; base64-obfuscated on disk (0600)
	Cookies  map[string]CookieEntry `json:"cookies"`
	SavedAt  int64                  `json:"savedAt"`
}

// DisplayName returns the alias if set, otherwise account@host.
func (a AccountRecord) DisplayName() string {
	if strings.TrimSpace(a.Alias) != "" {
		return a.Alias
	}
	host := strings.TrimPrefix(strings.TrimPrefix(a.BaseURL, "https://"), "http://")
	if idx := strings.IndexByte(host, '/'); idx >= 0 {
		host = host[:idx]
	}
	if a.Account != "" && host != "" {
		return a.Account + "@" + host
	}
	return a.Account
}

// AccountID computes the deterministic 12-hex-char ID matching dsh-zentao-panel.
func AccountID(baseURL, account string) string {
	key := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\n" + strings.TrimSpace(account)
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
}

// NormAlias trims and caps an account alias to 30 runes.
func NormAlias(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 30 {
		r = r[:30]
	}
	return string(r)
}

// AccountSummary is a safe view of an account without password/cookies.
type AccountSummary struct {
	ID       string
	BaseURL  string
	Account  string
	Alias    string
	LoggedIn bool
}

// DisplayName returns alias or account@host.
func (a AccountSummary) DisplayName() string {
	return AccountRecord{BaseURL: a.BaseURL, Account: a.Account, Alias: a.Alias}.DisplayName()
}

// ImageData holds downloaded image bytes and detected media type.
type ImageData struct {
	Name      string
	MediaType string
	Bytes     []byte
}
