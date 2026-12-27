package term

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ChoiceOption describes one single-keypress option in Prompter.Choose.
type ChoiceOption struct {
	Key     byte   // single lowercase ASCII key, e.g. 'r', 'k', 'd'
	Label   string // short human-readable label, e.g. "Replace", "Keep current"
	Default bool   // chosen when pressing Enter
}

// Prompter handles colored, single-keypress TTY prompts with safe line-buffered
// fallback for piped stdin, /dev/null, and unit tests.
type Prompter struct {
	in  io.Reader
	buf *bufio.Reader
	out io.Writer
	st  Styler
}

// NewPrompter creates a Prompter reading from in and writing styled prompts to out.
func NewPrompter(in io.Reader, out io.Writer) *Prompter {
	if in == nil {
		in = strings.NewReader("")
	}
	if out == nil {
		out = io.Discard
	}
	return &Prompter{
		in:  in,
		buf: bufio.NewReader(in),
		out: out,
		st:  ForWriter(out),
	}
}

// Confirm displays a colored [Y/n] or [y/N] prompt and returns immediately on a
// single y/n/Enter keypress when stdin is an interactive TTY.
// Pending buffered TTY input (such as a leftover Enter after a previous single-key answer)
// is discarded before printing so stray keypresses never answer the next prompt.
// EOF (including /dev/null and Ctrl-D) always returns (false, nil).
func (p *Prompter) Confirm(ctx context.Context, question string, defaultYes bool) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	f, saved, isTTY := enterCBreakAndDrain(p.in)
	if isTTY {
		defer restoreTTY(f, saved)
	}

	var hint string
	if defaultYes {
		hint = p.st.Dim("[") + p.st.Green(p.st.Bold("Y")) + p.st.Dim("/n]")
	} else {
		hint = p.st.Dim("[y/") + p.st.BoldYellow("N") + p.st.Dim("]")
	}
	fmt.Fprintf(p.out, "  %s %s %s ", p.st.Cyan("?"), p.st.Bold(question), hint)

	defKey := byte('n')
	if defaultYes {
		defKey = 'y'
	}
	var (
		key byte
		err error
	)
	if isTTY {
		key, err = readSingleKey(ctx, f, []byte{'y', 'n'}, defKey)
	} else {
		key, err = p.readLineChoice(ctx, []byte{'y', 'n'}, defKey)
	}
	if err != nil {
		if err == io.EOF {
			fmt.Fprintln(p.out)
			return false, nil
		}
		fmt.Fprintln(p.out)
		return false, err
	}
	if key == 'y' {
		fmt.Fprintf(p.out, "%s\n", p.st.Green("Yes"))
		return true, nil
	}
	fmt.Fprintf(p.out, "%s\n", p.st.Dim("No"))
	return false, nil
}

// Choose displays a multi-option single-keypress prompt and returns the chosen
// lowercase key byte. EOF returns (0, io.EOF).
func (p *Prompter) Choose(ctx context.Context, question string, options []ChoiceOption) (byte, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	f, saved, isTTY := enterCBreakAndDrain(p.in)
	if isTTY {
		defer restoreTTY(f, saved)
	}

	fmt.Fprintf(p.out, "  %s %s\n", p.st.Cyan("?"), p.st.Bold(question))

	valid := make([]byte, 0, len(options))
	labels := make(map[byte]string, len(options))
	var defKey byte
	var parts []string
	for _, opt := range options {
		k := lowerASCII(opt.Key)
		valid = append(valid, k)
		labels[k] = opt.Label
		if opt.Default {
			defKey = k
			parts = append(parts,
				p.st.Dim("[")+p.st.Green(p.st.Bold(strings.ToUpper(string(k))))+p.st.Dim("] ")+p.st.Bold(opt.Label))
		} else {
			parts = append(parts,
				p.st.Dim("[")+p.st.Cyan(string(k))+p.st.Dim("] ")+opt.Label)
		}
	}
	fmt.Fprintf(p.out, "    %s %s ", strings.Join(parts, "  "), p.st.Cyan("›"))

	var (
		key byte
		err error
	)
	if isTTY {
		key, err = readSingleKey(ctx, f, valid, defKey)
	} else {
		key, err = p.readLineChoice(ctx, valid, defKey)
	}
	if err != nil {
		fmt.Fprintln(p.out)
		return 0, err
	}
	lbl := labels[key]
	if key == defKey {
		fmt.Fprintf(p.out, "%s\n", p.st.Green(lbl))
	} else {
		fmt.Fprintf(p.out, "%s\n", p.st.Cyan(lbl))
	}
	return key, nil
}

func (p *Prompter) readLineChoice(ctx context.Context, valid []byte, defKey byte) (byte, error) {
	type res struct {
		line string
		err  error
	}
	for {
		ch := make(chan res, 1)
		go func() {
			line, err := p.buf.ReadString('\n')
			ch <- res{line: line, err: err}
		}()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case r := <-ch:
			if r.err != nil && r.line == "" {
				return 0, io.EOF
			}
			trimmed := strings.TrimSpace(strings.ToLower(r.line))
			if trimmed == "" {
				if defKey != 0 {
					return defKey, nil
				}
				continue
			}
			chKey := trimmed[0]
			for _, v := range valid {
				if chKey == v {
					return v, nil
				}
			}
		}
	}
}

func readSingleKey(ctx context.Context, f *os.File, valid []byte, defKey byte) (byte, error) {
	type readRes struct {
		b   byte
		err error
	}
	for {
		ch := make(chan readRes, 1)
		go func() {
			var b [1]byte
			n, err := f.Read(b[:])
			if n > 0 {
				ch <- readRes{b: b[0]}
				return
			}
			if err == nil {
				err = io.EOF
			}
			ch <- readRes{err: err}
		}()

		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case r := <-ch:
			if r.err != nil {
				return 0, io.EOF
			}
			switch r.b {
			case 0x03: // Ctrl-C
				return 0, context.Canceled
			case 0x04: // Ctrl-D
				return 0, io.EOF
			case '\r', '\n':
				if defKey != 0 {
					return defKey, nil
				}
			default:
				k := lowerASCII(r.b)
				for _, v := range valid {
					if k == v {
						return v, nil
					}
				}
			}
		}
	}
}

// enterCBreakAndDrain switches f into single-keystroke mode (-icanon -echo, keeping isig
// for Ctrl-C) and discards any pending unread bytes (such as a stray Enter pressed after a
// previous single-key answer) when f is a real interactive TTY.
// Returns (nil, "", false) for pipes, files, and /dev/null.
func enterCBreakAndDrain(in io.Reader) (*os.File, string, bool) {
	f, ok := in.(*os.File)
	if !ok {
		return nil, "", false
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return nil, "", false
	}
	saveCmd := exec.Command("stty", "-g")
	saveCmd.Stdin = f
	savedBytes, err := saveCmd.Output()
	if err != nil {
		return nil, "", false
	}
	saved := strings.TrimSpace(string(savedBytes))
	if saved == "" {
		return nil, "", false
	}
	// F3: drain any leftover pending bytes with non-blocking min 0 time 0 before reading.
	drainCmd := exec.Command("stty", "-icanon", "-echo", "min", "0", "time", "0")
	drainCmd.Stdin = f
	if err := drainCmd.Run(); err != nil {
		return nil, "", false
	}
	var junk [64]byte
	for {
		n, rErr := f.Read(junk[:])
		if n <= 0 || rErr != nil {
			break
		}
	}
	setCmd := exec.Command("stty", "-icanon", "-echo", "min", "1", "time", "0")
	setCmd.Stdin = f
	if err := setCmd.Run(); err != nil {
		restoreTTY(f, saved)
		return nil, "", false
	}
	return f, saved, true
}

func restoreTTY(f *os.File, saved string) {
	cmd := exec.Command("stty", saved)
	cmd.Stdin = f
	_ = cmd.Run()
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}
