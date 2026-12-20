// cmd_completion.go generates shell completion scripts for bash, zsh, and powershell.
package main

import (
	"fmt"
	"io"
	"strings"
)

func cmdCompletion(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: colabgpu completion <bash|zsh|powershell>")
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "bash":
		_, err := io.WriteString(out, bashCompletion)
		return err
	case "zsh":
		_, err := io.WriteString(out, zshCompletion)
		return err
	case "powershell", "pwsh":
		_, err := io.WriteString(out, psCompletion)
		return err
	default:
		return fmt.Errorf("unknown shell %q (use bash, zsh, or powershell)", args[0])
	}
}

const bashCompletion = `_colabgpu_complete() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local cmds="exec shell init daemon status stop login logout doctor skill completion version help"
  local flags="--serve --pi --keep --wait --new --no-alloc --sync --pull --max-cu --out --force --idle --ttl --port --ctx --runtime --json --dry-run --reset --all --adc -g --gpu -n --workers -m -j -e"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "${cmds} ${flags}" -- "${cur}") )
    return 0
  fi
  if [[ ${COMP_WORDS[1]} == "completion" ]]; then
    COMPREPLY=( $(compgen -W "bash zsh powershell" -- "${cur}") )
    return 0
  fi
  COMPREPLY=( $(compgen -W "${flags}" -- "${cur}") )
}
complete -F _colabgpu_complete colabgpu
`

const zshCompletion = `#compdef colabgpu
_colabgpu() {
  local -a cmds flags
  cmds=(
    'exec:Run remote GPU jobs with sync, checkpoint pull, and CU guard'
    'shell:Open interactive remote GPU shell and port forward'
    'init:Create PEP 723 grpo/sft/eval starter script'
    'daemon:Always-on PQC daemon sleeping at 0 CU/hr'
    'status:Live CU balance, GPUs, and HF models'
    'stop:Stop local PQC proxy and active Colab GPU'
    'login:Sign in with Google Colab'
    'logout:Sign out (--reset clears oauth.json and CA)'
    'doctor:Diagnose auth, API, PQC CA, port, and leases'
    'skill:Install or print agent SKILL.md'
    'completion:Generate shell completions'
    'version:Print version'
    'help:Show usage'
  )
  flags=('--serve' '--pi' '--keep' '--wait' '--new' '--no-alloc' '--sync' '--pull' '--max-cu' '--out' '--force' '--idle' '--ttl' '--port' '--ctx' '--runtime' '--json' '--dry-run' '--reset' '--all' '--adc' '-g' '--gpu' '-n' '--workers' '-m' '-j' '-e')
  if (( CURRENT == 2 )); then
    _describe 'command' cmds
  elif [[ ${words[2]} == "completion" ]]; then
    _values 'shell' bash zsh powershell
  else
    _values 'flag' $flags
  fi
}
_colabgpu "$@"
`

const psCompletion = `Register-ArgumentCompleter -Native -CommandName colabgpu -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  $tokens = $commandAst.CommandElements
  $cmds = @('exec','shell','init','daemon','status','stop','login','logout','doctor','skill','completion','version','help')
  $flags = @('--serve','--pi','--keep','--wait','--new','--no-alloc','--sync','--pull','--max-cu','--out','--force','--idle','--ttl','--port','--ctx','--runtime','--json','--dry-run','--reset','--all','--adc','-g','--gpu','-n','--workers','-m','-j','-e')
  $pool = if ($tokens.Count -le 2 -and -not $wordToComplete.StartsWith('-')) { $cmds } elseif ($tokens.Count -ge 2 -and $tokens[1].Value -eq 'completion') { @('bash','zsh','powershell') } else { $cmds + $flags }
  $pool | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object { [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_) }
}
`
