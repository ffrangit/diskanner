package tui

import (
	"image/color"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	lip "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type design struct {
	background, foreground                                                   color.Color
	panel, header, text, muted, accent, selection, success, warning, failure lip.Style
}

func newDesign(dark bool, profile colorprofile.Profile) design {
	pick := lip.Complete(profile)
	tone := func(darkRGB, lightRGB, dark16, light16, dark256, light256 string) color.Color {
		if profile <= colorprofile.ASCII {
			return nil
		}
		if dark {
			return pick(lip.Color(dark16), lip.Color(dark256), lip.Color(darkRGB))
		}
		return pick(lip.Color(light16), lip.Color(light256), lip.Color(lightRGB))
	}
	bg := tone("#10151C", "#F4F8FA", "0", "15", "233", "255")
	panel := tone("#19232E", "#E6EEF3", "0", "15", "235", "254")
	text := tone("#E6EDF3", "#172C38", "15", "0", "255", "235")
	muted := tone("#A5B7C8", "#405B6A", "7", "0", "250", "239")
	accent := tone("#67D4E5", "#005D70", "14", "4", "81", "24")
	selection := tone("#203D49", "#CDE9ED", "4", "7", "23", "153")
	success := tone("#6DCE9B", "#216542", "10", "2", "114", "29")
	warning := tone("#E0AC67", "#794509", "11", "0", "179", "94")
	failure := tone("#E57373", "#9C262D", "9", "1", "210", "124")
	return design{
		background: bg, foreground: text,
		panel:     lip.NewStyle().Background(panel).Foreground(text),
		header:    lip.NewStyle().Foreground(accent).Bold(true),
		text:      lip.NewStyle().Foreground(text),
		muted:     lip.NewStyle().Foreground(muted),
		accent:    lip.NewStyle().Foreground(accent).Bold(true),
		selection: lip.NewStyle().Background(selection).Foreground(text).Bold(true),
		success:   lip.NewStyle().Foreground(success).Bold(true),
		warning:   lip.NewStyle().Foreground(warning).Bold(true),
		failure:   lip.NewStyle().Foreground(failure).Bold(true),
	}
}

func (m *model) updateDesign() {
	m.styles = newDesign(m.dark, m.profile)
	style := textinput.DefaultStyles(m.dark)
	style.Focused.Prompt, style.Blurred.Prompt = m.styles.accent, m.styles.muted
	style.Focused.Text, style.Blurred.Text = m.styles.text, m.styles.text
	style.Focused.Placeholder, style.Blurred.Placeholder = m.styles.muted, m.styles.muted
	style.Cursor.Color = m.styles.foreground
	m.path.SetStyles(style)
	m.search.SetStyles(style)
}

func safe(text string) string {
	quoted := strconv.Quote(text)
	return quoted[1 : len(quoted)-1]
}

func pathNeedsEscape(path string) bool {
	return !utf8.ValidString(path) || strings.ContainsFunc(path, func(r rune) bool {
		return r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func asciiPath(path string) string {
	quoted := strconv.QuoteToASCII(path)
	return quoted[1 : len(quoted)-1]
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

func pad(s string, width int) string {
	s = fit(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func align(left, right string, width int) string {
	right = fit(right, width)
	gap := ansi.StringWidth(right)
	return pad(left, max(0, width-gap-1)) + strings.Repeat(" ", min(1, max(width-gap, 0))) + right
}
