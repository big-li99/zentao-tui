package zentao

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

var (
	reBraceImg       = regexp.MustCompile(`^\{([^{}]+)\}$`)
	reScheme         = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	reMultiNewline   = regexp.MustCompile(`\n{3,}`)
	rePureDigits     = regexp.MustCompile(`^\d+$`)
	reActionTime     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}(?::\d{2})?,?\s*`)
	reImageMarker    = regexp.MustCompile(`[ \t]*\[图片(?:[：:][^\]\n]*)?\][ \t]*`)
	reTrailingSpaces = regexp.MustCompile(`[ \t]+\n`)
	reWhitespace     = regexp.MustCompile(`\s+`)
	reHasHTMLTag     = regexp.MustCompile(`<[a-zA-Z!/]`)
	reCleanName      = regexp.MustCompile(`[()\[\]{}\s]`)
)

// ImageDisplayName turns "{35861.png}" or "http://host/file-read-35861.png" into "35861.png".
func ImageDisplayName(src string) string {
	raw := strings.TrimSpace(src)
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	s := strings.TrimPrefix(strings.TrimSuffix(raw, "}"), "{")
	if decoded, err := url.QueryUnescape(s); err == nil {
		s = decoded
	}
	if idx := strings.IndexAny(s, "?#"); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	s = reCleanName.ReplaceAllString(s, "")
	if len(s) >= 10 && strings.EqualFold(s[:10], "file-read-") {
		s = s[10:]
	}
	if s == "" || len(s) > 120 {
		return ""
	}
	return s
}

// NormalizeImageURL normalizes ZenTao HTML image src values into downloadable absolute URLs.
// Handles absolute URLs, protocol-relative URLs, "{35861.png}" placeholders, and relative paths.
func NormalizeImageURL(src, baseURL string) string {
	raw := strings.TrimSpace(src)
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return raw
	}
	if reScheme.MatchString(raw) {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		u, err := url.Parse(base)
		if err != nil || u.Scheme == "" {
			return ""
		}
		return u.Scheme + ":" + raw
	}
	if m := reBraceImg.FindStringSubmatch(raw); m != nil {
		return base + "/file-read-" + m[1]
	}
	if strings.HasPrefix(raw, "/") {
		return base + raw
	}
	return base + "/" + raw
}

// ExtractImageRefs parses HTML and returns deduplicated, order-preserving image references.
func ExtractImageRefs(rawHTML, baseURL string) []ImageRef {
	if strings.TrimSpace(rawHTML) == "" {
		return nil
	}
	z := xhtml.NewTokenizer(strings.NewReader(rawHTML))
	seen := make(map[string]struct{})
	var out []ImageRef
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		if tt == xhtml.StartTagToken || tt == xhtml.SelfClosingTagToken {
			tn, hasAttr := z.TagName()
			if !strings.EqualFold(string(tn), "img") || !hasAttr {
				continue
			}
			var src string
			for {
				k, v, more := z.TagAttr()
				if strings.EqualFold(string(k), "src") {
					src = string(v)
				}
				if !more {
					break
				}
			}
			u := NormalizeImageURL(src, baseURL)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			name := ImageDisplayName(src)
			if name == "" {
				name = "image"
			}
			out = append(out, ImageRef{URL: u, Name: name})
		}
	}
	return out
}

// HTMLToText converts ZenTao HTML fragments into clean plain text,
// replacing <img> tags with "[图片：filename]" markers.
func HTMLToText(rawHTML string) string {
	if strings.TrimSpace(rawHTML) == "" {
		return ""
	}
	var b strings.Builder
	z := xhtml.NewTokenizer(strings.NewReader(rawHTML))
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			break
		}
		switch tt {
		case xhtml.TextToken:
			b.Write(z.Text())
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			tn, hasAttr := z.TagName()
			tag := strings.ToLower(string(tn))
			switch tag {
			case "br":
				b.WriteByte('\n')
			case "li":
				b.WriteString("• ")
			case "img":
				var src string
				if hasAttr {
					for {
						k, v, more := z.TagAttr()
						if strings.EqualFold(string(k), "src") {
							src = string(v)
						}
						if !more {
							break
						}
					}
				}
				name := ImageDisplayName(src)
				if name != "" {
					b.WriteString("[图片：")
					b.WriteString(name)
					b.WriteByte(']')
				} else {
					b.WriteString("[图片]")
				}
			}
		case xhtml.EndTagToken:
			tn, _ := z.TagName()
			tag := strings.ToLower(string(tn))
			switch tag {
			case "p", "div", "li", "ol", "ul", "tr", "h1", "h2", "h3", "h4", "h5", "h6":
				b.WriteByte('\n')
			}
		}
	}
	s := strings.ReplaceAll(b.String(), "\u00a0", " ")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reMultiNewline.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// StripImageMarkers removes "[图片：xxx]" / "[图片]" placeholders from converted text.
func StripImageMarkers(text string) string {
	s := reImageMarker.ReplaceAllString(text, "")
	s = reTrailingSpaces.ReplaceAllString(s, "\n")
	s = reMultiNewline.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// SniffImageMediaType detects PNG, JPEG, GIF, or WEBP from magic bytes.
func SniffImageMediaType(buf []byte) string {
	if len(buf) >= 8 && bytes.Equal(buf[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png"
	}
	if len(buf) >= 3 && buf[0] == 0xff && buf[1] == 0xd8 && buf[2] == 0xff {
		return "image/jpeg"
	}
	if len(buf) >= 6 && string(buf[:4]) == "GIF8" {
		return "image/gif"
	}
	if len(buf) >= 12 && string(buf[:4]) == "RIFF" && string(buf[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

func refID(v any) *int {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		if id, ok := x["id"]; ok {
			return refID(id)
		}
		if val, ok := x["value"]; ok {
			return refID(val)
		}
		return nil
	case float64:
		n := int(x)
		if n > 0 {
			return &n
		}
		return nil
	case json.Number:
		n, err := x.Int64()
		if err == nil && n > 0 {
			iv := int(n)
			return &iv
		}
		return nil
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		n, err := strconv.Atoi(s)
		if err == nil && n > 0 {
			return &n
		}
		return nil
	default:
		return nil
	}
}

func intOrNil(v any) *int {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case float64:
		n := int(x)
		return &n
	case json.Number:
		if n, err := x.Int64(); err == nil {
			iv := int(n)
			return &iv
		}
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		if n, err := strconv.Atoi(s); err == nil {
			return &n
		}
	}
	return nil
}

func numOrNil(v any) *float64 {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case float64:
		f := x
		return &f
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return &f
		}
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(x, "%"))
		if s == "" {
			return nil
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return &f
		}
	}
	return nil
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	default:
		return fmt.Sprint(x)
	}
}

func refName(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"realname", "name", "title", "account"} {
			if s := strings.TrimSpace(strVal(x[k])); s != "" {
				return s
			}
		}
		return ""
	case float64, json.Number:
		return ""
	case string:
		return strings.TrimSpace(x)
	default:
		return ""
	}
}

// nameFrom only accepts real human-readable names; pure digit strings ("49", "58") are ignored.
func nameFrom(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"name", "title"} {
			if s := strings.TrimSpace(strVal(x[k])); s != "" && !rePureDigits.MatchString(s) {
				return s
			}
		}
		return ""
	case string:
		s := strings.TrimSpace(x)
		if s == "" || rePureDigits.MatchString(s) {
			return ""
		}
		return s
	default:
		return ""
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstIntPtr(vals ...*int) *int {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// ParseCard converts a raw ZenTao JSON map into a normalized Card.
func ParseCard(kind Kind, raw map[string]any, baseURL string) Card {
	idPtr := refID(raw["id"])
	id := 0
	if idPtr != nil {
		id = *idPtr
	}
	title := firstNonEmpty(strVal(raw["name"]), strVal(raw["title"]), fmt.Sprintf("#%d", id))
	htmlBody := firstNonEmpty(strVal(raw["desc"]), strVal(raw["steps"]), strVal(raw["spec"]))
	descBrief := ""
	if htmlBody != "" {
		descBrief = truncateRunes(HTMLToText(htmlBody), 300)
	}
	var severity *int
	if kind == KindBug {
		severity = intOrNil(raw["severity"])
	}
	return Card{
		Kind:          kind,
		ID:            id,
		Title:         title,
		Status:        strings.TrimSpace(strVal(raw["status"])),
		Pri:           intOrNil(raw["pri"]),
		Severity:      severity,
		Deadline:      strings.TrimSpace(strVal(raw["deadline"])),
		AssignedTo:    refName(raw["assignedTo"]),
		OpenedBy:      refName(raw["openedBy"]),
		OpenedDate:    strings.TrimSpace(strVal(raw["openedDate"])),
		Execution:     refID(raw["execution"]),
		ExecutionName: firstNonEmpty(nameFrom(raw["executionName"]), nameFrom(raw["execution"])),
		Project:       refID(raw["project"]),
		ProjectName:   firstNonEmpty(nameFrom(raw["projectName"]), nameFrom(raw["project"])),
		Product:       refID(raw["product"]),
		ProductName:   firstNonEmpty(nameFrom(raw["productName"]), nameFrom(raw["product"])),
		Module:        refID(raw["module"]),
		ModuleTitle:   firstNonEmpty(nameFrom(raw["moduleTitle"]), nameFrom(raw["module"])),
		Estimate:      numOrNil(raw["estimate"]),
		Consumed:      numOrNil(raw["consumed"]),
		Left:          numOrNil(raw["left"]),
		Progress:      numOrNil(raw["progress"]),
		StoryID:       firstIntPtr(refID(raw["story"]), refID(raw["storyID"])),
		StoryTitle:    refName(raw["storyTitle"]),
		FromBug:       refID(raw["fromBug"]),
		URL:           ViewURL(baseURL, kind, id),
		CloseURL:      FinishURL(baseURL, kind, id),
		DescBrief:     descBrief,
		Images:        ExtractImageRefs(htmlBody, baseURL),
	}
}

func shortHistValue(v any) string {
	if v == nil {
		return ""
	}
	s := strVal(v)
	if reHasHTMLTag.MatchString(s) {
		s = HTMLToText(s)
	}
	s = strings.TrimSpace(reWhitespace.ReplaceAllString(s, " "))
	r := []rune(s)
	if len(r) > 80 {
		return string(r[:80]) + "…"
	}
	return s
}

func stripActionTime(s string) string {
	return strings.TrimSpace(reActionTime.ReplaceAllString(s, ""))
}

// ParseActions maps v1 detail actions into a clean timeline slice.
func ParseActions(raw any, baseURL string) []Action {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	var out []Action
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		commentHTML := strings.TrimSpace(strVal(m["comment"]))
		desc := stripActionTime(HTMLToText(strVal(m["desc"])))
		comment := ""
		var imgs []ImageRef
		if commentHTML != "" {
			comment = HTMLToText(commentHTML)
			imgs = ExtractImageRefs(commentHTML, baseURL)
		}
		var hist []HistoryItem
		if rawHist, ok := m["history"].([]any); ok {
			for _, hi := range rawHist {
				hm, ok := hi.(map[string]any)
				if !ok {
					continue
				}
				field := firstNonEmpty(strVal(hm["fieldName"]), strVal(hm["field"]))
				if field == "" {
					continue
				}
				hist = append(hist, HistoryItem{
					Field: field,
					Old:   shortHistValue(hm["old"]),
					New:   shortHistValue(hm["new"]),
				})
			}
		}
		if desc == "" && comment == "" && len(hist) == 0 {
			continue
		}
		out = append(out, Action{
			Actor:   strings.TrimSpace(strVal(m["actor"])),
			Action:  strings.TrimSpace(strVal(m["action"])),
			Date:    strings.TrimSpace(strVal(m["date"])),
			Desc:    desc,
			Comment: comment,
			Images:  imgs,
			History: hist,
		})
	}
	return out
}

// ParseDetail converts a raw v1 detail response into Detail, optionally merging
// missing attribution fields (such as ProjectName) from a list-level fallback card.
func ParseDetail(kind Kind, raw map[string]any, baseURL string, fallback *Card) Detail {
	card := ParseCard(kind, raw, baseURL)
	if fallback != nil {
		if card.ProjectName == "" {
			card.ProjectName = fallback.ProjectName
		}
		if card.ExecutionName == "" {
			card.ExecutionName = fallback.ExecutionName
		}
		if card.ProductName == "" {
			card.ProductName = fallback.ProductName
		}
		if card.ModuleTitle == "" {
			card.ModuleTitle = fallback.ModuleTitle
		}
		if card.Deadline == "" {
			card.Deadline = fallback.Deadline
		}
		if card.StoryTitle == "" {
			card.StoryTitle = fallback.StoryTitle
		}
	}
	htmlBody := firstNonEmpty(strVal(raw["desc"]), strVal(raw["steps"]), strVal(raw["spec"]))
	det := Detail{
		Card:    card,
		Desc:    HTMLToText(htmlBody),
		Actions: ParseActions(raw["actions"], baseURL),
		Type:    strings.TrimSpace(strVal(raw["type"])),
	}
	switch kind {
	case KindBug:
		det.Confirmed = intOrNil(raw["confirmed"])
		det.ResolvedBuild = strings.TrimSpace(strVal(raw["resolvedBuild"]))
	case KindStory:
		det.Stage = strings.TrimSpace(strVal(raw["stage"]))
	case KindTask:
		det.EstStarted = strings.TrimSpace(strVal(raw["estStarted"]))
	}
	return det
}
