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

	"github.com/SmitMachhi/colabllm/internal/auth"
	"github.com/SmitMachhi/colabllm/internal/colab"
	"github.com/SmitMachhi/colabllm/skills/colabgpu"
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
		fmt.Fprintln(out, "\nGoogle Cloud CLI is required for verified 1-click Google sign-in.")
		fmt.Fprintf(out, "  Install command: %s\n", display)
		fmt.Fprint(out, "Install Google Cloud CLI and sign in now? [Y/n]: ")
		ans, _ := rd.ReadString('\n')
		low := strings.ToLower(strings.TrimSpace(ans))
		if low == "" || low == "y" || low == "yes" {
			if _, err := auth.InstallGcloud(ctx, in, out); err != nil {
				return err
			}
			if err := auth.LoginWithGcloud(ctx, cfg.QuotaProject, in, out); err != nil {
				return err
			}
			return verifyAndSync(ctx, cfg, out)
		}
	}
	printOAuthSetup(out, destPath)
	fmt.Fprint(out, "Paste/drop client_secret.json path (Enter to cancel): ")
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
	installHint := "Install Google Cloud CLI (https://cloud.google.com/sdk/docs/install)"
	switch runtime.GOOS {
	case "windows":
		installHint = "winget install Google.CloudSDK"
	case "darwin":
		installHint = "brew install --cask google-cloud-sdk"
	}
	fmt.Fprintln(out, "First-time Google Colab sign-in — pick one option:")
	fmt.Fprintln(out, "  Option 1 (Recommended — verified Google login, zero GCP Console steps):")
	fmt.Fprintf(out, "    %s  ->  then run: colabgpu login\n", installHint)
	fmt.Fprintf(out, "  Option 2 (Without gcloud — bring your own %s):\n", destPath)
	fmt.Fprintln(out, "    1. Create GCP project: https://console.cloud.google.com/projectcreate")
	fmt.Fprintln(out, "    2. Enable Colab API:   https://console.cloud.google.com/apis/library/colaboratory.googleapis.com")
	fmt.Fprintln(out, "    3. Create Desktop OAuth JSON -> save as oauth.json (or ~/.colab-cli-oauth-config.json)")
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
