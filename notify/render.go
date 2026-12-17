package notify

import (
	"strings"
	"unicode/utf8"
)

// MaxMessageBytes is the maximum UTF-8 size of a rendered report. It is the
// strictest content limit among the supported channels (WeCom markdown is
// 4096 bytes), so every renderer keeps its output within this bound.
const MaxMessageBytes = 4096

// DefaultNote is the Note footer shown when MESSAGE_BODY is empty.
const DefaultNote = "This message was sent by message (https://github.com/taylor840326/message)."

const outputTruncatedMarker = "… [truncated]"

type renderStyle int

const (
	styleMarkdown renderStyle = iota
	styleDingTalk
	styleCard
	styleText
	styleSlack
)

func (m Message) render(style renderStyle, prefix, suffix string, maxBytes int) string {
	return m.renderWith(style, prefix, suffix, maxBytes, true)
}

// renderWith builds the complete report. When withNote is false the Note
// footer is omitted (Feishu cards render it as a separate note element).
func (m Message) renderWith(style renderStyle, prefix, suffix string, maxBytes int, withNote bool) string {
	if maxBytes <= 0 {
		maxBytes = MaxMessageBytes
	}
	fields := m.fields()
	note := ""
	if withNote {
		note = m.noteValue()
	}

	build := func(fs []field, output, note string) string {
		var b strings.Builder
		b.WriteString(prefix)
		if style != styleCard {
			b.WriteString(renderTitle(style, m.Title()))
			b.WriteByte('\n')
		}
		for _, f := range fs {
			b.WriteString(renderField(style, f))
			b.WriteByte('\n')
		}
		if output != "" {
			b.WriteByte('\n')
			b.WriteString(output)
			b.WriteByte('\n')
		}
		s := strings.TrimRight(b.String(), "\n")
		if suffix != "" {
			s += suffix
		}
		if withNote {
			if footer := renderFooter(style, note); footer != "" {
				if s != "" {
					s += "\n\n"
				}
				s += footer
			}
		}
		return strings.TrimRight(s, "\n")
	}

	stdout := strings.ToValidUTF8(m.Stdout, "\uFFFD")
	stderr := strings.ToValidUTF8(m.Stderr, "\uFFFD")
	hasOutput := stdout != "" || stderr != ""

	if hasOutput {
		// Reserve a fair slice for stdout/stderr so very long Command/Note
		// values cannot starve the captured output completely.
		reserve := len(renderOutputSections(stdout, stderr, maxBytes))
		if reserve > 512 {
			reserve = 512
		}
		if reserve > 0 {
			fields, note = fitContent(fields, note, maxBytes-2-reserve, withNote, func(fs []field, n string) string {
				return build(fs, "", n)
			})
		}
	}

	base := build(fields, "", note)
	var output string
	if hasOutput {
		remaining := maxBytes - len(base) - 2
		if remaining > 0 {
			output = renderOutputSections(stdout, stderr, remaining)
		}
	}
	s := build(fields, output, note)

	if len(s) > maxBytes {
		// Fallback: trim metadata and the Note footer further.
		if output != "" {
			target := maxBytes - 2 - len(output)
			if target < 0 {
				target = 0
			}
			fields, note = fitContent(fields, note, target, withNote, func(fs []field, n string) string {
				return build(fs, "", n)
			})
			base = build(fields, "", note)
			remaining := maxBytes - len(base) - 2
			if remaining > 0 {
				output = renderOutputSections(stdout, stderr, remaining)
			} else {
				output = ""
			}
		} else {
			fields, note = fitContent(fields, note, maxBytes, withNote, func(fs []field, n string) string {
				return build(fs, "", n)
			})
		}
		s = build(fields, output, note)
	}
	if len(s) > maxBytes {
		// Extreme guard for absurdly long prefixes/suffixes (for example a
		// huge mention list): keep a valid UTF-8 prefix within the limit.
		s = prefixBytes(s, maxBytes)
	}
	return s
}

func renderFooter(style renderStyle, note string) string {
	line := "Note: " + note
	switch style {
	case styleMarkdown:
		// WeCom renders the "comment" font color as muted gray.
		return `<font color="comment">` + line + `</font>`
	case styleDingTalk:
		// DingTalk markdown has no font size/color control; a quote is the
		// closest subtle footer style it supports.
		return "> " + line
	default:
		return line
	}
}

func renderTitle(style renderStyle, title string) string {
	switch style {
	case styleMarkdown, styleDingTalk:
		return "**" + title + "**"
	case styleSlack:
		return "*" + title + "*"
	default:
		return title
	}
}

func renderField(style renderStyle, f field) string {
	switch style {
	case styleMarkdown, styleDingTalk:
		if f.label == "Command" {
			return "> Command: `" + f.value + "`"
		}
		return "> " + f.label + ": " + f.value
	case styleCard:
		return "**" + f.label + "**: " + f.value
	case styleSlack:
		if f.label == "Command" {
			return "*Command*: `" + f.value + "`"
		}
		return "*" + f.label + "*: " + f.value
	default:
		return f.label + ": " + f.value
	}
}

// fitContent trims the long free-text fields (Command, Host) and the Note
// value until build produces at most target bytes. It is a fallback used to
// keep the whole message within MaxMessageBytes.
func fitContent(fs []field, note string, target int, withNote bool, build func([]field, string) string) ([]field, string) {
	out := append([]field(nil), fs...)
	curNote := note
	for {
		base := build(out, curNote)
		over := len(base) - target
		if over <= 0 {
			return out, curNote
		}
		idx := -1
		maxLen := -1
		for i := range out {
			if !trimmableField(out[i].label) || out[i].value == "" {
				continue
			}
			if len(out[i].value) > maxLen {
				maxLen = len(out[i].value)
				idx = i
			}
		}
		if withNote && len(curNote) > 0 && len(curNote) > maxLen {
			maxLen = len(curNote)
			idx = -2
		}
		if idx == -1 {
			return out, curNote
		}
		if idx == -2 {
			newBudget := len(curNote) - over
			if newBudget < 0 {
				newBudget = 0
			}
			if newBudget >= len(curNote) {
				newBudget = len(curNote) - 1
			}
			next := prefixWithEllipsis(curNote, newBudget)
			if next == curNote {
				if curNote == "" {
					return out, curNote
				}
				next = ""
			}
			curNote = next
			continue
		}
		cur := out[idx].value
		newBudget := len(cur) - over
		if newBudget < 0 {
			newBudget = 0
		}
		if newBudget >= len(cur) {
			newBudget = len(cur) - 1
		}
		next := prefixWithEllipsis(cur, newBudget)
		if next == cur {
			next = ""
		}
		out[idx].value = next
	}
}

func trimmableField(label string) bool {
	return label == "Command" || label == "Host"
}

// renderOutputSections formats stdout and stderr as separate labeled fenced
// code blocks within maxBytes (UTF-8 bytes). When truncated, the tail is kept
// and a truncation marker is placed at the start of the block.
func renderOutputSections(stdout, stderr string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if stdout == "" && stderr == "" {
		return ""
	}
	if stdout == "" {
		return renderOutputSection("stderr", stderr, maxBytes)
	}
	if stderr == "" {
		return renderOutputSection("stdout", stdout, maxBytes)
	}

	if full := formatOutputSection("stdout", stdout) + "\n\n" + formatOutputSection("stderr", stderr); len(full) <= maxBytes {
		return full
	}

	avail := maxBytes - 2
	if avail <= 0 {
		return ""
	}
	b1 := avail / 2
	b2 := avail - b1
	s1 := renderOutputSection("stdout", stdout, b1)
	s2 := renderOutputSection("stderr", stderr, b2)

	if len(s1) < b1 {
		s2 = renderOutputSection("stderr", stderr, b2+(b1-len(s1)))
	}
	if len(s2) < b2 {
		s1 = renderOutputSection("stdout", stdout, b1+(b2-len(s2)))
	}
	if s1 == "" && s2 == "" {
		return ""
	}
	if s1 == "" {
		return s2
	}
	if s2 == "" {
		return s1
	}
	if len(s1)+2+len(s2) > maxBytes {
		// Guard against any rounding in the redistribution above.
		return renderOutputSection("stdout", stdout, maxBytes/2)
	}
	return s1 + "\n\n" + s2
}

func formatOutputSection(label, body string) string {
	fence := fenceFor(body)
	sep := "\n"
	if strings.HasSuffix(body, "\n") {
		sep = ""
	}
	return label + ":\n" + fence + "\n" + body + sep + fence
}

func fenceFor(s string) string {
	maxRun, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	n := 3
	if maxRun >= n {
		n = maxRun + 1
	}
	return strings.Repeat("`", n)
}

func renderOutputSection(label, content string, maxBytes int) string {
	if content == "" || maxBytes <= 0 {
		return ""
	}
	if full := formatOutputSection(label, content); len(full) <= maxBytes {
		return full
	}
	bodyPrefix := outputTruncatedMarker + "\n"
	if len(formatOutputSection(label, bodyPrefix)) > maxBytes {
		return ""
	}
	lo, hi := 0, len(content)
	best := ""
	for lo <= hi {
		mid := lo + (hi-lo)/2
		kept := suffixBytes(content, mid)
		sec := formatOutputSection(label, bodyPrefix+kept)
		if len(sec) <= maxBytes {
			if len(sec) >= len(best) {
				best = sec
			}
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func suffixBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func prefixBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func prefixWithEllipsis(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes < len(ellipsis) {
		return ""
	}
	return prefixBytes(s, maxBytes-len(ellipsis)) + ellipsis
}
