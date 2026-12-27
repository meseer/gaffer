package term

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

func TestPrompterConfirmDefaultsAndAnswers(t *testing.T) {
	var out bytes.Buffer
	p := NewPrompter(strings.NewReader("y\nn\n\n\n"), &out)

	got, err := p.Confirm(context.Background(), "First?", false)
	if err != nil || !got {
		t.Fatalf("expected (true, nil), got (%v, %v)", got, err)
	}
	got, err = p.Confirm(context.Background(), "Second?", true)
	if err != nil || got {
		t.Fatalf("expected (false, nil), got (%v, %v)", got, err)
	}
	got, err = p.Confirm(context.Background(), "Third default yes?", true)
	if err != nil || !got {
		t.Fatalf("expected (true, nil) on empty Enter, got (%v, %v)", got, err)
	}
	got, err = p.Confirm(context.Background(), "Fourth default no?", false)
	if err != nil || got {
		t.Fatalf("expected (false, nil) on empty Enter, got (%v, %v)", got, err)
	}
}

func TestPrompterConfirmEOFIsAlwaysNo(t *testing.T) {
	var out bytes.Buffer
	p := NewPrompter(strings.NewReader(""), &out)
	got, err := p.Confirm(context.Background(), "Launch browser?", true)
	if err != nil || got {
		t.Fatalf("EOF must return (false, nil), got (%v, %v)", got, err)
	}

	// /dev/null passes ModeCharDevice on Unix; verify enterCBreak rejects it and returns No.
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	pNull := NewPrompter(devNull, &out)
	got, err = pNull.Confirm(context.Background(), "Launch browser on /dev/null?", true)
	if err != nil || got {
		t.Fatalf("/dev/null EOF must return (false, nil), got (%v, %v)", got, err)
	}
}

func TestPrompterChooseMatchesKeysAndDefault(t *testing.T) {
	var out bytes.Buffer
	p := NewPrompter(strings.NewReader("c\nk\n\n"), &out)
	opts := []ChoiceOption{
		{Key: 'r', Label: "Replace", Default: true},
		{Key: 'k', Label: "Keep current"},
		{Key: 'c', Label: "Compare with AI"},
	}

	k, err := p.Choose(context.Background(), "Switch workflow?", opts)
	if err != nil || k != 'c' {
		t.Fatalf("expected 'c', got %q (%v)", k, err)
	}
	k, err = p.Choose(context.Background(), "Switch workflow?", opts)
	if err != nil || k != 'k' {
		t.Fatalf("expected 'k', got %q (%v)", k, err)
	}
	k, err = p.Choose(context.Background(), "Switch workflow?", opts)
	if err != nil || k != 'r' {
		t.Fatalf("expected default 'r', got %q (%v)", k, err)
	}

	// EOF returns io.EOF.
	k, err = p.Choose(context.Background(), "EOF?", opts)
	if err != io.EOF || k != 0 {
		t.Fatalf("expected (0, io.EOF), got (%q, %v)", k, err)
	}
}
