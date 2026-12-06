// cmd_auth.go implements colabgpu login (via verified gcloud ADC or oauth.json) and logout.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/colab"
	"github.com/SmitMachhi/colabgpu/internal/tui"
	"github.com/SmitMachhi/colabgpu/skills/colabgpu"
)

func cmdLogin(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	useADC := fs.Bool("adc", false, "Sign in with verified Google Cloud CLI (gcloud) ADC")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"oauth-config": true, "project": true})); err != nil {
		return err
	}
	cfg := authConfig(*oauthPath, *project, 15*time.Second)
	if *useADC {
		if err := auth.LoginWithGcloud(ctx, *project, in, out); err != nil {
			return err
		}
		return verifyAndSync(ctx, cfg, out)
	}
	err := auth.Login(ctx, cfg, out)
	var noCfg *auth.NoOAuthConfigError
	if errors.As(err, &noCfg) {
		if auth.HasGcloud() && isTTY(in) && *oauthPath == "" {
			if gerr := auth.LoginWithGcloud(ctx, *project, in, out); gerr != nil {
				return gerr
			}
			return verifyAndSync(ctx, cfg, out)
		}
		return promptNoOAuth(ctx, cfg, noCfg.Path, err, in, out)
	}
	if err != nil {
		return err
	}
	return verifyAndSync(ctx, cfg, out)
}

func promptNoOAuth(ctx context.Context, cfg auth.Config, destPath string, origErr error, in io.Reader, out io.Writer) error {
	if !isTTY(in) {
		printOAuthSetup(out, destPath)
		return exitError{code: 2, err: origErr}
	}
	rd := bufio.NewReader(in)
	if bin, _, display := auth.InstallGcloudCommand(); bin != "" {
		fmt.Fprint(out, "\n  colabgpu · Sign in\n\n")
		fmt.Fprintln(out, "  Needs Google Cloud CLI (gcloud) to sign in.")
		fmt.Fprintf(out, "  \x1b[2m%s\x1b[0m\n\n", display)
		fmt.Fprint(out, "  Install and sign in? [Y/n] ")
		ans, _ := rd.ReadString('\n')
		low := strings.ToLower(strings.TrimSpace(ans))
		if low == "" || low == "y" || low == "yes" {
			err := tui.RunTaskAnimated(ctx, out, "Installing Google Cloud CLI", func(setStage func(string)) error {
				_, ierr := auth.InstallGcloud(ctx, in, setStage)
				return ierr
			})
			if err != nil {
				return err
			}
			if err := auth.LoginWithGcloud(ctx, cfg.QuotaProject, in, out); err != nil {
				return err
			}
			return verifyAndSync(ctx, cfg, out)
		}
	}
	printOAuthSetup(out, destPath)
	fmt.Fprint(out, "  oauth.json path (Enter to cancel): ")
	if line, rerr := rd.ReadString('\n'); rerr == nil && strings.TrimSpace(line) != "" {
		if ierr := auth.ImportOAuthJSON(line, destPath); ierr != nil {
			return ierr
		}
		if lerr := auth.Login(ctx, cfg, out); lerr != nil {
			return lerr
		}
		return verifyAndSync(ctx, cfg, out)
	}
	return exitError{code: 2, err: origErr}
}

func verifyAndSync(ctx context.Context, cfg auth.Config, out io.Writer) error {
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
	installHint := "https://cloud.google.com/sdk/docs/install"
	switch runtime.GOOS {
	case "windows":
		installHint = "winget install -e --id Google.CloudSDK"
	case "darwin":
		installHint = "brew install --cask google-cloud-sdk"
	}
	fmt.Fprint(out, "\n  colabgpu · Sign in\n\n")
	fmt.Fprintf(out, "  1. Install gcloud:  %s\n", installHint)
	fmt.Fprint(out, "     Then run:        colabgpu login\n\n")
	fmt.Fprintf(out, "  2. Or save an OAuth Desktop JSON to %s:\n", destPath)
	fmt.Fprintln(out, "     · https://console.cloud.google.com/projectcreate")
	fmt.Fprintln(out, "     · https://console.cloud.google.com/apis/library/colaboratory.googleapis.com")
}

func cmdLogout(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	all := fs.Bool("all", false, "Full reset: also remove oauth.json, CA certs, and local caches")
	reset := fs.Bool("reset", false, "Alias for --all")
	if err := fs.Parse(args); err != nil {
		return err
	}
	removed, err := auth.Logout(*all || *reset)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		fmt.Fprintln(out, "  Already logged out.")
		return nil
	}
	fmt.Fprintln(out, "  Logged out.")
	for _, p := range removed {
		fmt.Fprintf(out, "  \x1b[2m%s\x1b[0m\n", p)
	}
	return nil
}
