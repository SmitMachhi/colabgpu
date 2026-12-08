// cmd_doctor.go verifies live auth, Colab API, gcloud, PQC CA certs, port, and leases.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/SmitMachhi/colabgpu/internal/auth"
	"github.com/SmitMachhi/colabgpu/internal/catalog"
	"github.com/SmitMachhi/colabgpu/internal/colab"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

func cmdDoctor(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	vFlags := map[string]bool{"port": true, "oauth-config": true, "project": true}
	port := fs.Int("port", 18100, "Local PQC HTTPS port to inspect")
	oauthPath := fs.String("oauth-config", "", "Path to OAuth Desktop JSON")
	project := fs.String("project", "", "Google Cloud quota project ID")
	jsonMode := fs.Bool("json", false, "Emit JSON report")
	if err := fs.Parse(reorderFlags(args, vFlags)); err != nil {
		return err
	}
	cfg := authConfig(*oauthPath, *project, 15*time.Second)
	checks := append(checkAuthAndAPI(ctx, cfg), checkLocalEnv(ctx, *port)...)
	allOK := true
	for _, c := range checks {
		if c.Status == "fail" {
			allOK = false
		}
	}
	printDoctorReport(out, allOK, checks, *jsonMode)
	if !allOK {
		return exitError{code: 1, err: errors.New("doctor checks failed")}
	}
	return nil
}

func checkAuthAndAPI(ctx context.Context, cfg auth.Config) []doctorCheck {
	creds, err := auth.GetCredentials(ctx, cfg)
	if err != nil {
		return []doctorCheck{
			{Name: "auth", Status: "fail", Detail: err.Error(), Fix: "colabgpu login"},
			{Name: "colab_api", Status: "warn", Detail: "skipped (not signed in)", Fix: "colabgpu login"},
		}
	}
	proj := creds.QuotaProject
	if proj == "" {
		proj = "(none)"
	}
	checks := []doctorCheck{{Name: "auth", Status: "ok", Detail: "signed in · project " + proj}}
	cl := &colab.Client{Token: creds.AccessToken, QuotaProject: creds.QuotaProject, HTTP: cfg.HTTPClient}
	st, err := cl.FetchAccountStatus(ctx)
	if err != nil {
		return append(checks, doctorCheck{Name: "colab_api", Status: "fail", Detail: err.Error(), Fix: "colabgpu login"})
	}
	if st.Tier == "FREE" {
		return append(checks, doctorCheck{Name: "colab_api", Status: "fail", Detail: "FREE tier (Pro/Pro+ required)", Fix: "Upgrade Colab account"})
	}
	detail := fmt.Sprintf("%s · %d GPUs", st.Tier, len(st.EligibleGPUs))
	if st.CCU != nil {
		detail = fmt.Sprintf("%s · %.1f CU · %d GPUs", st.Tier, st.CCU.CurrentBalance, len(st.EligibleGPUs))
	}
	return append(checks, doctorCheck{Name: "colab_api", Status: "ok", Detail: detail})
}

func checkLocalEnv(ctx context.Context, port int) []doctorCheck {
	checks := []doctorCheck{checkGcloudStatus(), checkPQCCAStatus(), checkPortStatus(ctx, port)}
	return append(checks, checkLeaseHealth(colab.DefaultJournalPath(), 0))
}

func checkLeaseHealth(jPath string, localPort int) doctorCheck {
	leases := colab.ReadLeases(jPath)
	if len(leases) == 0 {
		return doctorCheck{Name: "leases", Status: "ok", Detail: "0 tracked runtimes"}
	}
	live, stale := 0, 0
	for _, l := range leases {
		if l.Detached || colab.ProcessAlive(l.PID) || (l.Port > 0 && l.Port == localPort) {
			live++
		} else {
			stale++
		}
	}
	if stale > 0 {
		return doctorCheck{Name: "leases", Status: "warn", Detail: fmt.Sprintf("%d stale, %d live lease(s)", stale, live), Fix: "colabgpu stop"}
	}
	return doctorCheck{Name: "leases", Status: "ok", Detail: fmt.Sprintf("%d active/kept runtime(s)", live)}
}

func checkGcloudStatus() doctorCheck {
	if p := auth.FindGcloud(); p != "" {
		return doctorCheck{Name: "gcloud", Status: "ok", Detail: p}
	}
	return doctorCheck{Name: "gcloud", Status: "warn", Detail: "not installed", Fix: "colabgpu login"}
}

func checkPQCCAStatus() doctorCheck {
	dir := auth.DefaultDir()
	_, errCert := os.Stat(filepath.Join(dir, "ca.pem"))
	_, errKey := os.Stat(filepath.Join(dir, "ca.key"))
	if errCert == nil && errKey == nil {
		return doctorCheck{Name: "pqc_ca", Status: "ok", Detail: filepath.Join(dir, "ca.pem")}
	}
	return doctorCheck{Name: "pqc_ca", Status: "ok", Detail: "will generate ECDSA P-384 CA on first serve"}
}

func checkPortStatus(ctx context.Context, port int) doctorCheck {
	if warm, ok := colab.ProbeLocalProxy(ctx, auth.DefaultDir(), port); ok {
		return doctorCheck{Name: "port", Status: "ok", Detail: fmt.Sprintf("127.0.0.1:%d serving %s (%s)", port, warm.Model, catalog.ChipDisplayName(warm.GPU))}
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return doctorCheck{Name: "port", Status: "warn", Detail: fmt.Sprintf("127.0.0.1:%d busy", port), Fix: fmt.Sprintf("pass --port %d", port+1)}
	}
	_ = ln.Close()
	return doctorCheck{Name: "port", Status: "ok", Detail: fmt.Sprintf("127.0.0.1:%d free", port)}
}

func printDoctorReport(out io.Writer, allOK bool, checks []doctorCheck, asJSON bool) {
	if asJSON {
		_ = json.NewEncoder(out).Encode(map[string]any{"ok": allOK, "checks": checks})
		return
	}
	fmt.Fprint(out, "\n  colabgpu · Doctor\n\n")
	for _, c := range checks {
		mark := "\x1b[32m✓\x1b[0m"
		if c.Status == "warn" {
			mark = "\x1b[33m!\x1b[0m"
		} else if c.Status == "fail" {
			mark = "\x1b[31m✗\x1b[0m"
		}
		fmt.Fprintf(out, "  %s  %-10s %s\n", mark, c.Name, c.Detail)
		if c.Fix != "" {
			fmt.Fprintf(out, "     \x1b[2mfix: %s\x1b[0m\n", c.Fix)
		}
	}
	fmt.Fprintln(out)
}
