package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	reset   = "\x1b[0m"
	bold    = "\x1b[1m"
	dim     = "\x1b[2m"
	red     = "\x1b[31m"
	boldRed = "\x1b[1;31m"
	green   = "\x1b[32m"
	yellow  = "\x1b[33m"
	cyan    = "\x1b[36m"
	boldYel = "\x1b[1;33m"
)

// Styler applies restrained, semantic ANSI colors when Enabled is true.
// When Enabled is false (pipes, tests, NO_COLOR, TERM=dumb), every method returns s unchanged.
type Styler struct {
	Enabled bool
}

// ForWriter returns a Styler enabled only when w is an interactive TTY and
// neither NO_COLOR nor TERM=dumb disables color (CLICOLOR_FORCE=1 overrides TTY detection).
func ForWriter(w io.Writer) Styler {
	return Styler{Enabled: ShouldColor(w, os.Getenv)}
}

// ShouldColor reports whether ANSI colors should be emitted to w given an env lookup function.
func ShouldColor(w io.Writer, getenv func(string) string) bool {
	if getenv("NO_COLOR") != "" {
		return false
	}
	if force := getenv("CLICOLOR_FORCE"); force != "" && force != "0" {
		return true
	}
	if strings.EqualFold(getenv("TERM"), "dumb") {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func (s Styler) wrap(code, text string) string {
	if !s.Enabled || text == "" {
		return text
	}
	return code + text + reset
}

func (s Styler) Bold(text string) string       { return s.wrap(bold, text) }
func (s Styler) Dim(text string) string        { return s.wrap(dim, text) }
func (s Styler) Red(text string) string        { return s.wrap(red, text) }
func (s Styler) BoldRed(text string) string    { return s.wrap(boldRed, text) }
func (s Styler) Green(text string) string      { return s.wrap(green, text) }
func (s Styler) Yellow(text string) string     { return s.wrap(yellow, text) }
func (s Styler) BoldYellow(text string) string { return s.wrap(boldYel, text) }
func (s Styler) Cyan(text string) string       { return s.wrap(cyan, text) }

// Cell is a table value paired with an optional style function applied after width measurement.
type Cell struct {
	Text  string
	Style func(string) string
}

// Plain returns an unstyled table cell.
func Plain(text string) Cell { return Cell{Text: text} }

// WriteTable writes a left-aligned table whose column widths are computed strictly from
// visible rune counts (so ANSI color codes never distort column alignment).
func WriteTable(w io.Writer, st Styler, headers []string, rows [][]Cell) {
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, row := range rows {
		for i := 0; i < len(row) && i < len(widths); i++ {
			if n := utf8.RuneCountInString(row[i].Text); n > widths[i] {
				widths[i] = n
			}
		}
	}

	writeRow := func(cells []Cell) {
		var b strings.Builder
		for i, c := range cells {
			styled := c.Text
			if c.Style != nil {
				styled = c.Style(c.Text)
			}
			b.WriteString(styled)
			if i < len(cells)-1 {
				pad := widths[i] - utf8.RuneCountInString(c.Text) + 2
				if pad < 2 {
					pad = 2
				}
				b.WriteString(strings.Repeat(" ", pad))
			}
		}
		fmt.Fprintln(w, b.String())
	}

	hdrCells := make([]Cell, len(headers))
	for i, h := range headers {
		hdrCells[i] = Cell{Text: h, Style: st.Bold}
	}
	writeRow(hdrCells)
	for _, row := range rows {
		writeRow(row)
	}
}
