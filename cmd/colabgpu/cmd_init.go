// cmd_init.go creates hackable PEP 723 starter scripts (`grpo`, `sft`, `eval`) for remote GPU runs.
package main

import (
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

//go:embed templates/*.py
var starterTemplates embed.FS

var starterNames = map[string]string{
	"grpo": "train_grpo.py",
	"sft":  "train_sft.py",
	"eval": "eval_model.py",
}

func cmdInit(args []string, out io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: colabgpu init <grpo|sft|eval> [--out <file>] [--force]")
	}
	kind := strings.ToLower(strings.TrimSpace(args[0]))
	defaultName, ok := starterNames[kind]
	if !ok {
		return fmt.Errorf("unknown starter %q (use grpo, sft, or eval)", args[0])
	}
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	outFile := fs.String("out", defaultName, "Output Python script path")
	force := fs.Bool("force", false, "Overwrite existing file")
	if err := fs.Parse(reorderFlags(args[1:], map[string]bool{"out": true})); err != nil {
		return err
	}
	data, err := starterTemplates.ReadFile("templates/" + kind + ".py")
	if err != nil {
		return err
	}
	if _, err := os.Stat(*outFile); err == nil && !*force {
		return fmt.Errorf("%s already exists (pass --force to overwrite)", *outFile)
	}
	if dir := filepath.Dir(*outFile); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(*outFile, data, 0644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Created %s (PEP 723 uv script, SIGINT checkpoint safe)\n", *outFile)
	fmt.Fprintf(out, "Next: colabgpu exec -g A100 --sync . --pull ./out --max-cu 15 -- uv run %s\n", filepath.ToSlash(*outFile))
	return nil
}
