package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SmitMachhi/colabllm/internal/auth"
)

func TestE2EADCAutoDetectRefreshAndColabCLIConfig(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s := string(raw)
		if !strings.Contains(s, "grant_type=refresh_token") || !strings.Contains(s, "client_id=adc-client") || !strings.Contains(s, "refresh_token=adc-refresh") {
			http.Error(w, "bad token request: "+s, http.StatusBadRequest)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"adc-live-tok","expires_in":3600}`)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	adcPath := filepath.Join(tmp, "adc.json")
	adcRaw, _ := json.Marshal(map[string]string{
		"type": "authorized_user", "client_id": "adc-client", "client_secret": "sec",
		"refresh_token": "adc-refresh", "quota_project_id": "adc-proj-42", "token_uri": srv.URL + "/token",
	})
	if err := os.WriteFile(adcPath, adcRaw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	cfg := auth.Config{TokenCachePath: filepath.Join(tmp, "token.json"), HTTPClient: srv.Client()}

	creds, err := auth.GetCredentials(context.Background(), cfg)
	if err != nil {
		t.Fatalf("first GetCredentials(ADC): %v", err)
	}
	if creds.AccessToken != "adc-live-tok" || creds.QuotaProject != "adc-proj-42" || hits.Load() != 1 {
		t.Fatalf("unexpected ADC creds (%+v, hits=%d)", creds, hits.Load())
	}
	creds2, err := auth.GetCredentials(context.Background(), cfg)
	if err != nil || creds2.AccessToken != "adc-live-tok" || hits.Load() != 1 {
		t.Fatalf("second GetCredentials should reuse cached token without hitting network: %+v, hits=%d, err=%v", creds2, hits.Load(), err)
	}

	flatSrc := filepath.Join(tmp, ".colab-cli-oauth-config.json")
	nestSrc := filepath.Join(tmp, "nested.json")
	_ = os.WriteFile(flatSrc, []byte(`{"client_id":"flat-id"}`), 0600)
	_ = os.WriteFile(nestSrc, []byte(`{"installed":{"client_id":"nest-id"}}`), 0600)
	if err := auth.ImportOAuthJSON(flatSrc, filepath.Join(tmp, "out1.json")); err != nil {
		t.Fatalf("ImportOAuthJSON flat colab-cli format failed: %v", err)
	}
	if err := auth.ImportOAuthJSON(nestSrc, filepath.Join(tmp, "out2.json")); err != nil {
		t.Fatalf("ImportOAuthJSON nested format failed: %v", err)
	}

	cli := buildCLI(t)
	out, code := cli.run("", "login")
	if code != 2 || !strings.Contains(out, "gcloud") || !strings.Contains(out, "console.cloud.google.com/projectcreate") || !strings.Contains(out, "error[E0101]") {
		t.Fatalf("login setup output = (%d, %q)", code, out)
	}
}

func TestE2EGcloudAutoLoginAndProjectSetup(t *testing.T) {
	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "gcloud.log")
	t.Setenv("COLABGPU_TEST_LOG", logFile)
	if runtime.GOOS == "windows" {
		script := "@echo off\r\necho %*>> \"%COLABGPU_TEST_LOG%\"\r\nif \"%1 %2\"==\"config get-value\" echo (unset)\r\nif \"%1 %2\"==\"projects list\" echo demo-proj-7\r\nexit /b 0\r\n"
		if err := os.WriteFile(filepath.Join(binDir, "gcloud.cmd"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	} else {
		script := "#!/bin/sh\necho \"$*\" >> \"$COLABGPU_TEST_LOG\"\n[ \"$1 $2\" = \"config get-value\" ] && echo \"(unset)\"\n[ \"$1 $2\" = \"projects list\" ] && echo \"demo-proj-7\"\nexit 0\n"
		if err := os.WriteFile(filepath.Join(binDir, "gcloud"), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if !auth.HasGcloud() || !strings.HasPrefix(auth.FindGcloud(), binDir) {
		t.Fatalf("FindGcloud() = %q, want under %s", auth.FindGcloud(), binDir)
	}
	var out bytes.Buffer
	if err := auth.LoginWithGcloud(context.Background(), "", strings.NewReader(""), &out); err != nil {
		t.Fatalf("LoginWithGcloud: %v", err)
	}
	logged, _ := os.ReadFile(logFile)
	s := string(logged)
	for _, want := range []string{"auth application-default login --scopes=", "colaboratory.googleapis.com --project demo-proj-7", "set-quota-project demo-proj-7"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in gcloud call log:\n%s", want, s)
		}
	}
	if _, _, disp := auth.InstallGcloudCommand(); disp == "" {
		t.Fatal("InstallGcloudCommand display empty")
	}
}
