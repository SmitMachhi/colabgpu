// cmd_ops.go implements login, stop, and skill subcommands.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/skills/colabgpu"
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
		printOAuthSetup(out, noCfg.Path)
		if isTTY(in) {
			fmt.Fprint(out, "Paste/drop downloaded client_secret.json path (Enter to cancel): ")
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
	if synced, serr := skill.EnsureInstalled(); serr == nil && len(synced) > 0 {
		fmt.Fprintf(out, "Agent skill synced: %s\n", strings.Join(synced, ", "))
	}
	return nil
}

func printOAuthSetup(out io.Writer, destPath string) {
	fmt.Fprintf(out, "First-time Google Colab OAuth setup (needed once -> %s):\n", destPath)
	fmt.Fprintln(out, "  1. Create a free GCP project: https://console.cloud.google.com/projectcreate")
	fmt.Fprintln(out, "  2. Enable Colab API:          https://console.cloud.google.com/apis/library/colaboratory.googleapis.com")
	fmt.Fprintln(out, "  3. Set OAuth External + Desktop client JSON -> save as oauth.json")
}

func cmdLogout(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	all := fs.Bool("all", false, "Also remove cached oauth.json client config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	removed, err := auth.Logout(*all)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		fmt.Fprintln(out, "Already logged out.")
		return nil
	}
	fmt.Fprintf(out, "Logged out (removed %d file(s)):\n", len(removed))
	for _, p := range removed {
		fmt.Fprintf(out, "  %s\n", p)
	}
	fmt.Fprintln(out, "Run \"colabgpu login\" to sign in again.")
	return nil
}

func cmdStop(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	port := fs.Int("port", 18100, "Local proxy port to signal")
	rtName := fs.String("runtime", "", "Specific Colab runtime name to delete")
	allRuntimes := fs.Bool("all", false, "Delete ALL active Colab runtimes (including browser notebooks)")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"port": true, "runtime": true, "oauth-config": true, "project": true})); err != nil {
		return err
	}
	proxyStopped := colab.StopLocalProxy(ctx, auth.DefaultDir(), *port)
	jPath := colab.DefaultJournalPath()
	leases := colab.ReadLeases(jPath)
	if strings.TrimSpace(*rtName) == "" && !*allRuntimes && len(leases) == 0 {
		if proxyStopped {
			fmt.Fprintln(out, "Stopped local PQC proxy. No colabgpu Colab runtimes.")
		} else {
			fmt.Fprintln(out, "No active colabgpu runtimes or local proxy.")
		}
		return nil
	}
	cl, err := authedClient(ctx, *oauthPath, *project)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*rtName) != "" {
		if err := cl.DeleteRuntime(ctx, *rtName); err != nil {
			return err
		}
		_ = colab.RemoveLease(jPath, *rtName)
		fmt.Fprintf(out, "Deleted runtime %s\n", *rtName)
		return nil
	}
	n := stopManagedLeases(ctx, cl, jPath, *allRuntimes)
	if n == 0 {
		fmt.Fprintln(out, "No active colabgpu runtimes.")
	} else {
		fmt.Fprintf(out, "Stopped %d runtime(s).\n", n)
	}
	return nil
}

func authedClient(ctx context.Context, oauthPath, project string) (*colab.Client, error) {
	cfg := authConfig(oauthPath, project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return nil, mapAuthErr(err)
	}
	return &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}, nil
}

func stopManagedLeases(ctx context.Context, cl *colab.Client, jPath string, includeAll bool) int {
	reaped, _ := colab.ReapStale(ctx, cl, jPath)
	count := len(reaped)
	for _, l := range colab.ReadLeases(jPath) {
		if cl.DeleteRuntime(ctx, l.RuntimeName) == nil {
			_ = colab.RemoveLease(jPath, l.RuntimeName)
			count++
		}
	}
	if !includeAll {
		return count
	}
	if runtimes, err := cl.ListRuntimes(ctx); err == nil {
		for _, rt := range runtimes {
			if cl.DeleteRuntime(ctx, rt.Name) == nil {
				_ = colab.RemoveLease(jPath, rt.Name)
				count++
			}
		}
	}
	return count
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
