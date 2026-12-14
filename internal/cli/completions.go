package cli

import (
	"fmt"
	"os"
)

// cmdCompletions implements `spark completions <bash|zsh|fish>`.
func cmdCompletions(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: spark completions <bash|zsh|fish>")
		return 2
	}
	script, ok := CompletionScript(args[0])
	if !ok {
		fmt.Fprintf(os.Stderr, "spark completions: unknown shell %q (want bash|zsh|fish)\n", args[0])
		return 2
	}
	fmt.Print(script)
	return 0
}

// CompletionScript returns the completion script for a shell.
// Scripts are static templates kept in sync with the flag definitions
// in cli.go — the test in completions_test.go guards command coverage.
func CompletionScript(shell string) (string, bool) {
	switch shell {
	case "bash":
		return bashCompletion, true
	case "zsh":
		return zshCompletion, true
	case "fish":
		return fishCompletion, true
	default:
		return "", false
	}
}

const bashCompletion = `# bash completion for spark
_spark() {
    local cur prev
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev="${COMP_WORDS[COMP_CWORD-1]}"
    COMPREPLY=()
    if [[ COMP_CWORD -eq 1 ]]; then
        COMPREPLY=( $(compgen -W "doctor ports ps env run watch clean db new completions version help" -- "$cur") )
        return 0
    fi
    local cmd="${COMP_WORDS[1]}"
    if [[ "$cmd" == "env" && COMP_CWORD -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "check sync" -- "$cur") )
        return 0
    fi
    if [[ "$cmd" == "db" && COMP_CWORD -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "check" -- "$cur") )
        return 0
    fi
    if [[ "$cmd" == "completions" && COMP_CWORD -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "bash zsh fish" -- "$cur") )
        return 0
    fi
    if [[ "$prev" == "-template" || "$prev" == "--template" ]]; then
        COMPREPLY=( $(compgen -W "go rust ts" -- "$cur") )
        return 0
    fi
    local flags=""
    case "$cmd" in
        doctor) flags="-dir --dir -json --json -strict --strict -deep --deep" ;;
        ports) flags="-kill --kill -y -watch --watch -interval --interval" ;;
        ps) flags="-limit --limit -sort --sort" ;;
        env) flags="-dir --dir -force --force" ;;
        run) flags="-config --config -no-failfast --no-failfast -watch --watch -dir --dir -interval --interval -debounce --debounce -ignore --ignore" ;;
        watch) flags="-config --config -no-failfast --no-failfast -dir --dir -interval --interval -debounce --debounce -ignore --ignore" ;;
        clean) flags="-dir --dir -delete --delete -y -large --large -min --min -top --top -json --json" ;;
        db) flags="-dir --dir -timeout --timeout -json --json" ;;
        new) flags="-template --template -dir --dir -no-git --no-git" ;;
    esac
    COMPREPLY=( $(compgen -W "$flags" -- "$cur") )
    return 0
}
complete -F _spark spark
`

// The _arguments branches first strip the subcommand word from `words`
// (and decrement CURRENT): _arguments treats a preceding positional word
// as the completion context and then offers no options at all. After the
// strip it sees a plain `spark --flag` line, which it handles correctly
// (verified by pty tests against real zsh — see completions_test.go).
const zshCompletion = `#compdef spark
_spark() {
    local -a commands
    commands=(doctor ports ps env run watch clean db new completions version help)
    if (( CURRENT == 2 )); then
        _describe 'command' commands
        return
    fi
    local cmd="${words[2]}"
    case $cmd in
        doctor)
            words[2]=(); ((CURRENT--))
            _arguments '--dir=[project directory]:dir:_files' '--json[machine-readable output]' '--strict[warnings also fail the check]' '--deep[also check outdated dependencies]' ;;
        ports)
            words[2]=(); ((CURRENT--))
            _arguments '--kill=[kill the process listening on this port]:port:' '-y[do not ask for confirmation]' '--watch[live-refreshing table]' '--interval=[refresh interval for --watch]:duration:' ;;
        ps)
            words[2]=(); ((CURRENT--))
            _arguments '--limit=[rows to show]:n:' '--sort=[sort by]:sort:(mem pid)' ;;
        env)
            if (( CURRENT == 3 )) && [[ ${words[CURRENT]} != -* ]]; then
                _values 'subcommand' check sync
            elif (( CURRENT == 3 )); then
                words[2]=(); ((CURRENT--))
                _arguments '--dir=[project directory]:dir:_files' '--force[overwrite existing .env]'
            else
                words[2]=(); words[2]=(); CURRENT=$((CURRENT-2))
                _arguments '--dir=[project directory]:dir:_files' '--force[overwrite existing .env]'
            fi ;;
        run)
            words[2]=(); ((CURRENT--))
            _arguments '--config=[path to spark.json]:file:_files' '--no-failfast[keep other services running when one exits]' '--watch[restart services on file changes]' '--dir=[directory]:dir:_files' '--interval=[poll interval]:duration:' '--debounce=[quiet period]:duration:' '--ignore=[directory name to skip]:name:' ;;
        watch)
            words[2]=(); ((CURRENT--))
            _arguments '--config=[path to spark.json]:file:_files' '--no-failfast[keep other services running when one exits]' '--dir=[directory to watch]:dir:_files' '--interval=[poll interval]:duration:' '--debounce=[quiet period]:duration:' '--ignore=[directory name to skip]:name:' ;;
        clean)
            words[2]=(); ((CURRENT--))
            _arguments '--dir=[directory to scan]:dir:_files' '--delete[delete the listed candidates]' '-y[do not ask for confirmation]' '--large[list largest files instead]' '--min=[minimum size in MiB]:MiB:' '--top=[rows to show]:n:' '--json[machine-readable output]' ;;
        new)
            # Strip "new" and, once typed, the project-name positional:
            # _arguments offers no options while a positional precedes them.
            # (If words[3] is a flag, no name has been typed yet.)
            if (( CURRENT > 3 )) && [[ ${words[3]} != -* ]]; then
                words[2]=(); words[2]=(); CURRENT=$((CURRENT-2))
            else
                words[2]=(); ((CURRENT--))
            fi
            _arguments '--template=[template]:template:(go rust ts)' '--dir=[parent directory]:dir:_files' '--no-git[skip git init]' ;;
        completions)
            if (( CURRENT == 3 )); then
                _values 'shell' bash zsh fish
            fi ;;
        db)
            if (( CURRENT == 3 )) && [[ ${words[CURRENT]} != -* ]]; then
                _values 'subcommand' check
            elif (( CURRENT == 3 )); then
                words[2]=(); ((CURRENT--))
                _arguments '--dir=[directory]:dir:_files' '--timeout=[per-target timeout]:duration:' '--json[machine-readable output]'
            elif [[ ${words[3]} == check ]]; then
                words[2]=(); words[2]=(); CURRENT=$((CURRENT-2))
                _arguments '--dir=[directory]:dir:_files' '--timeout=[per-target timeout]:duration:' '--json[machine-readable output]'
            else
                words[2]=(); ((CURRENT--))
                _arguments '--dir=[directory]:dir:_files' '--timeout=[per-target timeout]:duration:' '--json[machine-readable output]'
            fi ;;
    esac
}
_spark "$@"
`

const fishCompletion = `# fish completion for spark
complete -c spark -n "__fish_use_subcommand" -a "doctor ports ps env run watch clean db new completions version help"
complete -c spark -n "__fish_seen_subcommand_from env; and __fish_missing_subcommand env" -a "check sync"
complete -c spark -n "__fish_seen_subcommand_from db; and __fish_missing_subcommand db" -a "check"
complete -c spark -n "__fish_seen_subcommand_from completions; and __fish_missing_subcommand completions" -a "bash zsh fish"

complete -c spark -n "__fish_seen_subcommand_from doctor" -o dir -r -d "project directory"
complete -c spark -n "__fish_seen_subcommand_from doctor" -o json -d "machine-readable output"
complete -c spark -n "__fish_seen_subcommand_from doctor" -o strict -d "warnings also fail the check"

complete -c spark -n "__fish_seen_subcommand_from ports" -o kill -r -d "kill the process listening on this port"
complete -c spark -n "__fish_seen_subcommand_from ports" -s y -d "do not ask for confirmation"
complete -c spark -n "__fish_seen_subcommand_from ports" -o watch -d "live-refreshing table"
complete -c spark -n "__fish_seen_subcommand_from ports" -o interval -r -d "refresh interval for --watch"

complete -c spark -n "__fish_seen_subcommand_from ps" -o limit -r -d "rows to show"
complete -c spark -n "__fish_seen_subcommand_from ps" -o sort -r -d "sort by (mem|pid)"

complete -c spark -n "__fish_seen_subcommand_from env" -o dir -r -d "project directory"
complete -c spark -n "__fish_seen_subcommand_from env" -o force -d "overwrite existing .env"

complete -c spark -n "__fish_seen_subcommand_from run" -o config -r -d "path to spark.json"
complete -c spark -n "__fish_seen_subcommand_from run" -o no-failfast -d "keep other services running when one exits"
complete -c spark -n "__fish_seen_subcommand_from run" -o watch -d "restart services on file changes"
complete -c spark -n "__fish_seen_subcommand_from run" -o dir -r -d "directory"
complete -c spark -n "__fish_seen_subcommand_from run" -o interval -r -d "poll interval"
complete -c spark -n "__fish_seen_subcommand_from run" -o debounce -r -d "quiet period before restarting"
complete -c spark -n "__fish_seen_subcommand_from run" -o ignore -r -d "directory name to skip"

complete -c spark -n "__fish_seen_subcommand_from watch" -o config -r -d "path to spark.json"
complete -c spark -n "__fish_seen_subcommand_from watch" -o no-failfast -d "keep other services running when one exits"
complete -c spark -n "__fish_seen_subcommand_from watch" -o dir -r -d "directory to watch"
complete -c spark -n "__fish_seen_subcommand_from watch" -o interval -r -d "poll interval"
complete -c spark -n "__fish_seen_subcommand_from watch" -o debounce -r -d "quiet period before restarting"
complete -c spark -n "__fish_seen_subcommand_from watch" -o ignore -r -d "directory name to skip"

complete -c spark -n "__fish_seen_subcommand_from clean" -o dir -r -d "directory to scan"
complete -c spark -n "__fish_seen_subcommand_from clean" -o delete -d "delete the listed candidates"
complete -c spark -n "__fish_seen_subcommand_from clean" -s y -d "do not ask for confirmation"
complete -c spark -n "__fish_seen_subcommand_from clean" -o large -d "list largest files instead"
complete -c spark -n "__fish_seen_subcommand_from clean" -o min -r -d "minimum size in MiB"
complete -c spark -n "__fish_seen_subcommand_from clean" -o top -r -d "rows to show"
complete -c spark -n "__fish_seen_subcommand_from clean" -o json -d "machine-readable output"

complete -c spark -n "__fish_seen_subcommand_from db" -o dir -r -d "directory to read .env from"
complete -c spark -n "__fish_seen_subcommand_from db" -o timeout -r -d "per-target timeout"
complete -c spark -n "__fish_seen_subcommand_from db" -o json -d "machine-readable output"

complete -c spark -n "__fish_seen_subcommand_from new" -o template -r -a "go rust ts" -d "template"
complete -c spark -n "__fish_seen_subcommand_from new" -o dir -r -d "parent directory"
complete -c spark -n "__fish_seen_subcommand_from new" -o no-git -d "skip git init"
`
