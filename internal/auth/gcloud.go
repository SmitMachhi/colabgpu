// gcloud.go runs one-step Google Cloud CLI login, project resolution, API enablement, and quota-project setup.
package auth

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

type cmdOutputFn func(ctx context.Context, args ...string) (string, error)

func loginWithGcloud(ctx context.Context, gcloudPath, explicitProj string, in io.Reader, out, errOut io.Writer) error {
	scopes := "openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory"
	cmd := exec.CommandContext(ctx, gcloudPath, "auth", "application-default", "login", "--scopes="+scopes)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
	if err := cmd.Run(); err != nil {
		return err
	}
	runOut := func(c context.Context, args ...string) (string, error) {
		b, err := exec.CommandContext(c, gcloudPath, args...).CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	configureGcloudProject(ctx, runOut, explicitProj, out)
	return nil
}

func configureGcloudProject(ctx context.Context, runOut cmdOutputFn, explicitProj string, out io.Writer) string {
	proj := findGcloudProject(ctx, runOut, explicitProj)
	if proj == "" {
		fmt.Fprintln(out, "No Google Cloud project found. Run: colabllm login --project YOUR_PROJECT_ID")
		return ""
	}
	if msg, err := runOut(ctx, "auth", "application-default", "set-quota-project", proj, "--quiet"); err != nil {
		fmt.Fprintf(out, "Warning: could not set quota project (%v: %s)\n", err, msg)
	}
	if msg, err := runOut(ctx, "services", "enable", "colaboratory.googleapis.com", "--project", proj, "--quiet"); err != nil {
		fmt.Fprintf(out, "Warning: could not enable colaboratory.googleapis.com (%v: %s)\n", err, msg)
	}
	fmt.Fprintf(out, "Configured quota project: %s\n", proj)
	return proj
}

func findGcloudProject(ctx context.Context, runOut cmdOutputFn, explicitProj string) string {
	if p := resolveQuotaProject(explicitProj, ""); p != "" {
		return p
	}
	if p, err := runOut(ctx, "config", "get-value", "core/project", "--quiet"); err == nil && isValidProjectValue(p) {
		return p
	}
	if p, err := runOut(ctx, "projects", "list", "--format=value(projectId)", "--limit=1", "--quiet"); err == nil {
		for _, line := range strings.Fields(p) {
			if isValidProjectValue(line) {
				return line
			}
		}
	}
	return ""
}

func isValidProjectValue(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && !strings.EqualFold(t, "(unset)")
}
