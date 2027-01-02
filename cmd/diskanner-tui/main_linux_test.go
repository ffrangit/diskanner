package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func TestArgumentsAndTerminalRequirement(t *testing.T) {
	var diagnostics bytes.Buffer
	if got := run(t.Context(), []string{"-help"}, os.Stdin, io.Discard, &diagnostics); got != 0 ||
		!strings.Contains(diagnostics.String(), "Usage: diskanner-tui") {
		t.Fatal(got, diagnostics.String())
	}
	diagnostics.Reset()
	if got := run(t.Context(), []string{"-bad\x1b"}, os.Stdin, io.Discard, &diagnostics); got != 2 ||
		!strings.Contains(diagnostics.String(), `-bad\x1b`) || strings.Contains(diagnostics.String(), "\x1b") {
		t.Fatal(got, diagnostics.String())
	}
	diagnostics.Reset()
	if got := run(t.Context(), nil, os.Stdin, io.Discard, &diagnostics); got != 1 ||
		!strings.Contains(diagnostics.String(), "requires terminal input and output") {
		t.Fatal(got, diagnostics.String())
	}
	diagnostics.Reset()
	if got := run(t.Context(), []string{"-scan-workers", "0"}, os.Stdin, io.Discard, &diagnostics); got != 2 ||
		!strings.Contains(diagnostics.String(), "Scan workers must be between 1 and 16") {
		t.Fatal(got, diagnostics.String())
	}
}
