package infer

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatStreamAndBatchJSONL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think \"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"GPU\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var one bytes.Buffer
	toks, _, err := ChatStream(context.Background(), srv.Client(), srv.URL, "qwen3", "hi", &one)
	if err != nil || toks != 3 || one.String() != "think Hello GPU" {
		t.Fatalf("ChatStream = (%d, %v, %q)", toks, err, one.String())
	}

	in := strings.NewReader("{\"id\":\"a\",\"prompt\":\"p1\"}\n{\"id\":\"b\",\"prompt\":\"p2\"}\n")
	var batchOut bytes.Buffer
	if _, err := BatchJSONL(context.Background(), srv.Client(), srv.URL, "qwen3", 2, in, &batchOut); err != nil {
		t.Fatalf("BatchJSONL err: %v", err)
	}
	got := batchOut.String()
	if !strings.Contains(got, `"id":"a"`) || !strings.Contains(got, `"text":"think Hello GPU"`) {
		t.Fatalf("unexpected batch output:\n%s", got)
	}
}
