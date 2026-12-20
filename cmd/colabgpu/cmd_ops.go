// cmd_ops.go implements stop and skill subcommands plus shared authed Colab client wiring.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/skills/colabgpu"
)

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
		removeExecSessionFor(auth.DefaultDir(), *rtName)
		fmt.Fprintf(out, "Deleted runtime %s\n", *rtName)
		return nil
	}
	n := stopManagedLeases(ctx, cl, jPath, *allRuntimes)
	if n == 0 {
		fmt.Fprintln(out, "No active colabgpu runtimes.")
	} else {
		clearExecSessions(auth.DefaultDir())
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
	return newColabClient(cfg, creds), nil
}

func newColabClient(cfg auth.Config, creds auth.Credentials) *colab.Client {
	var mu sync.Mutex
	return &colab.Client{
		Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient,
		TokenFunc: func(ctx context.Context) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			fresh, err := auth.GetCredentials(ctx, cfg)
			if err != nil {
				return "", err
			}
			return fresh.AccessToken, nil
		},
	}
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
