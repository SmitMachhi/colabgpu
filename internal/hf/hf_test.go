package hf

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchGGUFAndFit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[
			{"id":"org/Giant-405B-GGUF","downloads":500,"gguf":{"total":405000000000}},
			{"id":"org/Qwen3-14B-GGUF","downloads":900,"gguf":{"total":14000000000}},
			{"id":"org/Coder-7B-GGUF","downloads":800}
		]`)
	}))
	defer srv.Close()

	fits, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "qwen", []string{"T4", "L4"}, 5)
	if err != nil {
		t.Fatalf("SearchGGUF err: %v", err)
	}
	if len(fits) != 2 || fits[0].Model.ID != "org/Coder-7B-GGUF" {
		t.Fatalf("unexpected fits (expected 405B skipped and fastest fit first): %+v", fits)
	}
}
