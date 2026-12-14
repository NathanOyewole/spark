// Package ui: tiny terminal helpers — colour gating and status marks.
package ui

import (
	"fmt"
	"os"
	"strings"
)

// Enabled reports whether ANSI colour is appropriate for stdout.
func Enabled() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

var colorOn = Enabled()

// Colour wraps s in an ANSI SGR code when colour is enabled.
func Colour(code int, s string) string {
	if !colorOn {
		return s
	}
	return fmt.Sprintf("\x1b[%dm%s\x1b[0m", code, s)
}

func Bold(s string) string   { return Colour(1, s) }
func Dim(s string) string    { return Colour(2, s) }
func Red(s string) string    { return Colour(31, s) }
func Green(s string) string  { return Colour(32, s) }
func Yellow(s string) string { return Colour(33, s) }
func Cyan(s string) string   { return Colour(36, s) }

// Service colour palette for `spark run` prefixes (index cycles).
var palette = []int{36, 33, 35, 34, 32, 31, 93, 95}

func Service(i int, name string) string {
	label := fmt.Sprintf("[%s]", name)
	if !colorOn {
		return label
	}
	return Colour(palette[i%len(palette)], label)
}

// Mark returns the status glyph for a check result.
func Mark(status string) string {
	switch status {
	case "ok":
		return Green("✓")
	case "warn":
		return Yellow("⚠")
	case "fail":
		return Red("✗")
	default:
		return "?"
	}
}

// Table prints rows with columns aligned on 2+ spaces. Pure & testable.
func Table(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	ncol := 0
	for _, r := range rows {
		if len(r) > ncol {
			ncol = len(r)
		}
	}
	widths := make([]int, ncol)
	for _, r := range rows {
		for i, c := range r {
			// Measure visible width (strip ANSI for alignment safety).
			w := len(stripANSI(c))
			if w > widths[i] {
				widths[i] = w
			}
		}
	}
	var b strings.Builder
	for _, r := range rows {
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				pad := widths[i] - len(stripANSI(c)) + 2
				b.WriteString(strings.Repeat(" ", pad))
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func stripANSI(s string) string {
	var b strings.Builder
	inEsc := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			inEsc = true
		case inEsc && r == 'm':
			inEsc = false
		case !inEsc:
			b.WriteRune(r)
		}
	}
	return b.String()
}
