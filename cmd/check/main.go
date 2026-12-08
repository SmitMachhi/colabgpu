// Command check enforces colabgpu STB constraints, Python syntax, TLA+ invariants, and E2E tests.
// Dev tool only: excluded from the shipped colabgpu binary and PyPI wheels.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func main() {
	fast := flag.Bool("fast", false, "skip Tier 2 E2E test suite")
	flag.Parse()
	steps := []struct {
		name string
		fn   func() error
	}{
		{"gofmt", checkGofmt},
		{"go.mod zero-deps", checkGoMod},
		{"LOC limits (<200 file, <=50 func)", checkGoSizes},
		{"python py_compile", checkPyCompile},
		{"go vet", func() error { return runCmd("go", "vet", "./...") }},
		{"go build", checkBuild},
		{"tlc formal specs (6 configs)", runAllTLC},
	}
	if !*fast {
		steps = append(steps, struct {
			name string
			fn   func() error
		}{"go test E2E", func() error { return runCmd("go", "test", "-count=1", "./cmd/colabgpu") }})
	}
	for _, s := range steps {
		fmt.Printf("==> %s\n", s.name)
		if err := s.fn(); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL [%s]: %v\n", s.name, err)
			os.Exit(1)
		}
	}
	fmt.Println("ALL CHECKS PASSED")
}

func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func checkGofmt() error {
	out, err := exec.Command("gofmt", "-l", "cmd", "internal", "skills").CombinedOutput()
	if err != nil {
		return fmt.Errorf("gofmt: %w\n%s", err, out)
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		return fmt.Errorf("unformatted Go files:\n%s", s)
	}
	return nil
}

func checkGoMod() error {
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		return err
	}
	for i, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "require ") || strings.HasPrefix(t, "require(") {
			return fmt.Errorf("go.mod:%d contains forbidden require directive: %s", i+1, t)
		}
	}
	return nil
}

func checkGoSizes() error {
	for _, root := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return werr
			}
			return inspectGoFile(p)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func inspectGoFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := bytes.Count(raw, []byte{'\n'})
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		lines++
	}
	if lines >= 200 {
		return fmt.Errorf("%s has %d lines (limit <200)", path, lines)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, raw, 0)
	if err != nil {
		return err
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		n := fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line + 1
		if n > 50 {
			return fmt.Errorf("%s:%s is %d lines (limit <=50)", path, fn.Name.Name, n)
		}
	}
	return nil
}

func checkPyCompile() error {
	pyFiles, err := filepath.Glob(filepath.Join("internal", "colab", "*.py"))
	if err != nil {
		return err
	}
	if len(pyFiles) == 0 {
		return fmt.Errorf("no python files found under internal/colab")
	}
	py := findPython()
	if py == "" {
		return fmt.Errorf("python3/python interpreter not found for py_compile")
	}
	args := append([]string{"-m", "py_compile"}, pyFiles...)
	out, err := exec.Command(py, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s -m py_compile failed: %w\n%s", py, err, out)
	}
	return nil
}

func findPython() string {
	candidates := []string{"python3", "python"}
	if out, err := exec.Command("uv", "python", "find").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			candidates = append(candidates, p)
		}
	}
	for _, c := range candidates {
		if err := exec.Command(c, "-c", "import sys").Run(); err == nil {
			return c
		}
	}
	return ""
}

func checkBuild() error {
	tmpDir, err := os.MkdirTemp("", "colabgpu-build-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	bin := filepath.Join(tmpDir, "colabgpu")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	return runCmd("go", "build", "-o", bin, "./cmd/colabgpu")
}
