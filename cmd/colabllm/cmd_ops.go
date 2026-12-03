// cmd_ops.go implements login, stop, and skill subcommands.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/skills/colabllm"
)

func cmdLogin(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"oauth-config": true, "project": true})); err != nil {
		return err
	}
	cfg := authConfig(*oauthPath, *project, 15*time.Second)
	err := auth.Login(ctx, cfg, out)
	var noCfg *auth.NoOAuthConfigError
	if errors.As(err, &noCfg) {
		if isTTY(in) {
			fmt.Fprintf(out, "OAuth JSON not found at %s\nPaste/drop downloaded client_secret.json path (Enter to cancel): ", noCfg.Path)
			if line, rerr := bufio.NewReader(in).ReadString('\n'); rerr == nil && strings.TrimSpace(line) != "" {
				if ierr := auth.ImportOAuthJSON(line, noCfg.Path); ierr != nil {
					return ierr
				}
				return auth.Login(ctx, cfg, out)
			}
		}
		return exitError{code: 2, err: err}
	}
	if err != nil {
		return err
	}
	if creds, cerr := auth.GetCredentials(ctx, cfg); cerr == nil {
		cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
		if st, serr := cl.FetchAccountStatus(ctx); serr == nil {
			fmt.Fprintf(out, "Verified: %s (%s)\n", st.Tier, strings.Join(st.EligibleGPUs, ","))
		}
	}
	return nil
}

func cmdStop(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	port := fs.Int("port", 18100, "Local proxy port to signal")
	rtName := fs.String("runtime", "", "Specific Colab runtime name to delete")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"port": true, "runtime": true, "oauth-config": true, "project": true})); err != nil {
		return err
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/_colabllm/stop", *port), nil); err == nil {
		if resp, derr := (&http.Client{Timeout: time.Second}).Do(req); derr == nil {
			resp.Body.Close()
		}
	}
	cfg := authConfig(*oauthPath, *project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return mapAuthErr(err)
	}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	if strings.TrimSpace(*rtName) != "" {
		if err := cl.DeleteRuntime(ctx, *rtName); err != nil {
			return err
		}
		_ = colab.RemoveLease(colab.DefaultJournalPath(), *rtName)
		fmt.Fprintf(out, "Deleted runtime %s\n", *rtName)
		return nil
	}
	reaped, _ := colab.ReapStale(ctx, cl, colab.DefaultJournalPath())
	runtimes, err := cl.ListRuntimes(ctx)
	if err != nil {
		return err
	}
	for _, rt := range runtimes {
		if err := cl.DeleteRuntime(ctx, rt.Name); err == nil {
			_ = colab.RemoveLease(colab.DefaultJournalPath(), rt.Name)
			reaped = append(reaped, rt.Name)
		}
	}
	if len(reaped) == 0 {
		fmt.Fprintln(out, "No active Colab runtimes.")
	} else {
		fmt.Fprintf(out, "Stopped %d runtime(s).\n", len(reaped))
	}
	return nil
}

func cmdSkill(args []string, out io.Writer) error {
	sub := "install"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	dir := fs.String("dir", "", "Custom skill parent directory")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"dir": true})); err != nil {
		return err
	}
	switch sub {
	case "print":
		_, err := io.WriteString(out, skill.Content)
		return err
	case "install":
		paths, err := skill.Install(*dir)
		if err != nil {
			return err
		}
		for _, p := range paths {
			fmt.Fprintf(out, "Installed %s\n", p)
		}
		return nil
	default:
		return fmt.Errorf("unknown skill action %q (use install or print)", sub)
	}
}
