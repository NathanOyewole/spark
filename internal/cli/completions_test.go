package cli

import (
	"strings"
	"testing"
)

func TestCompletionScriptCoversCommands(t *testing.T) {
	commands := []string{"doctor", "ports", "ps", "env", "run", "watch", "clean", "db", "new", "completions"}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		script, ok := CompletionScript(shell)
		if !ok {
			t.Fatalf("%s: not ok", shell)
		}
		for _, cmd := range commands {
			if !strings.Contains(script, cmd) {
				t.Errorf("%s completion missing command %q", shell, cmd)
			}
		}
		if !strings.Contains(script, "spark") {
			t.Errorf("%s completion does not mention spark", shell)
		}
	}
	if _, ok := CompletionScript("powershell"); ok {
		t.Fatal("unknown shell should not be ok")
	}
	// Regression (found by live pty test): after a typed "--", zsh only
	// completes specs registered with "--name", so long flags must use
	// the double-dash form in the zsh (and bash) scripts.
	zsh, _ := CompletionScript("zsh")
	for _, want := range []string{"'--dir=[", "'--json[", "'--strict[", "'--deep[", "'--kill=[", "'--config=["} {
		if !strings.Contains(zsh, want) {
			t.Errorf("zsh completion missing double-dash spec %q", want)
		}
	}
	bash, _ := CompletionScript("bash")
	for _, want := range []string{"--dir", "--json", "--strict"} {
		if !strings.Contains(bash, want) {
			t.Errorf("bash completion missing %q", want)
		}
	}
}

func TestCompletionScriptsNotEmpty(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		s, _ := CompletionScript(shell)
		if len(s) < 200 {
			t.Fatalf("%s script suspiciously short (%d bytes)", shell, len(s))
		}
		if !strings.HasSuffix(s, "\n") {
			t.Errorf("%s script should end with newline", shell)
		}
	}
}
