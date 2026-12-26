package term

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }

func TestShouldColorEnvRules(t *testing.T) {
	var buf bytes.Buffer // non-TTY writer

	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if ShouldColor(&buf, env(nil)) {
		t.Fatal("non-TTY writer should default to no color")
	}
	if !ShouldColor(&buf, env(map[string]string{"CLICOLOR_FORCE": "1"})) {
		t.Fatal("CLICOLOR_FORCE=1 should enable color")
	}
	if ShouldColor(&buf, env(map[string]string{"CLICOLOR_FORCE": "1", "NO_COLOR": "1"})) {
		t.Fatal("NO_COLOR must override CLICOLOR_FORCE")
	}
	if ShouldColor(&buf, env(map[string]string{"TERM": "dumb"})) {
		t.Fatal("TERM=dumb must disable color")
	}
}

func TestStylerDisabledLeavesTextUntouched(t *testing.T) {
	st := Styler{Enabled: false}
	for _, got := range []string{
		st.Green("ok"), st.Yellow("warn"), st.Red("fail"),
		st.BoldRed("err"), st.BoldYellow("sudo"), st.Cyan("->"),
		st.Bold("HDR"), st.Dim("hint"),
	} {
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("disabled styler emitted ANSI escape: %q", got)
		}
	}
}

func TestWriteTableAlignsColoredAndPlainIdentically(t *testing.T) {
	headers := []string{"RUNNER", "STATUS", "REPO"}
	makeRows := func(st Styler) [][]Cell {
		return [][]Cell{
			{Plain("fistful-api-ci"), {Text: "online", Style: st.Green}, Plain("meseer/fistful-api")},
			{Plain("short"), {Text: "offline", Style: st.Red}, Plain("meseer/gaffer")},
		}
	}

	var plainBuf, colorBuf bytes.Buffer
	WriteTable(&plainBuf, Styler{Enabled: false}, headers, makeRows(Styler{Enabled: false}))
	WriteTable(&colorBuf, Styler{Enabled: true}, headers, makeRows(Styler{Enabled: true}))

	if !strings.Contains(colorBuf.String(), "\x1b[32monline\x1b[0m") {
		t.Fatalf("expected green ANSI escape in colored table:\n%s", colorBuf.String())
	}
	if stripANSI(colorBuf.String()) != plainBuf.String() {
		t.Fatalf("colored table alignment differs from plain table:\n--- plain ---\n%s\n--- stripped ---\n%s",
			plainBuf.String(), stripANSI(colorBuf.String()))
	}
}
