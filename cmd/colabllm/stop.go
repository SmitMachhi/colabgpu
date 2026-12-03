// stop.go implements `colabllm stop` via Google's official Colab REST API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/internal/ui"
)

func runStop(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	rtName := fs.String("runtime", "", "Specific runtime resource name to delete")
	oauthPath := fs.String("oauth-config", "", "Path to Google OAuth Desktop client JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	plain := fs.Bool("plain", false, "Plain text output without colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := authCfg(*oauthPath, *project, 15*time.Second)
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		if errors.Is(err, auth.ErrNotAuthenticated) {
			ui.RenderAuthHint(errOut, ui.UseColor(errOut, *plain))
			return errAuthHandled
		}
		return err
	}
	client := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	if strings.TrimSpace(*rtName) != "" {
		if err := client.DeleteRuntime(ctx, *rtName); err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted runtime %q.\n", *rtName)
		return nil
	}
	runtimes, err := client.ListRuntimes(ctx)
	if err != nil {
		return err
	}
	for _, rt := range runtimes {
		if err := client.DeleteRuntime(ctx, rt.Name); err != nil {
			return err
		}
		fmt.Fprintf(out, "Deleted runtime %q.\n", rt.Name)
	}
	if len(runtimes) == 0 {
		fmt.Fprintln(out, "No active Colab runtimes.")
	}
	return nil
}
