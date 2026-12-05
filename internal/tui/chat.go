// chat.go runs the interactive line prompt and authenticated PQC HTTPS chat loop.
package tui

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/SmitMachhi/colabllm/internal/infer"
)

// ChatLoop reads interactive turns over the authenticated PQC HTTPS endpoint until /quit or EOF.
func ChatLoop(ctx context.Context, client *http.Client, baseURL, apiKey, model string, in io.Reader, out io.Writer) error {
	fmt.Fprintf(out, "\n  READY on %s (model: %s)\n  Type a prompt or /quit:\n\n", baseURL, model)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for {
		fmt.Fprint(out, "  > ")
		if !sc.Scan() {
			return nil
		}
		q := strings.TrimSpace(sc.Text())
		if q == "" {
			continue
		}
		if q == "/quit" || q == "quit" || q == "exit" {
			return nil
		}
		fmt.Fprintln(out)
		if _, _, err := infer.ChatStreamAuth(ctx, client, baseURL, apiKey, model, q, out); err != nil {
			fmt.Fprintf(out, "\n  error: %v\n", err)
		}
		fmt.Fprintln(out)
	}
}
