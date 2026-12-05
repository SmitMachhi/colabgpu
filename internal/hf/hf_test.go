package hf

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchLLMFilterAndFetchRepo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "org/Custom-LLM-GGUF") {
			_, _ = io.WriteString(w, `{"id":"org/Custom-LLM-GGUF","pipeline_tag":"image-text-to-text","downloads":49000,"likes":14,"gguf":{"total":313326811966},"siblings":[{"rfilename":"Q4/model.gguf","size":137073273280},{"rfilename":"Q8/model.gguf","size":333201812736}]}`)
			return
		}
		_, _ = io.WriteString(w, `[
			{"id":"audio-cpp/audio.cpp-gguf","pipeline_tag":"audio-to-audio","downloads":10200000,"likes":337,"gguf":{"total":16600000}},
			{"id":"org/Qwen3-27B-GGUF","pipeline_tag":"text-generation","downloads":8700000,"likes":600,"gguf":{"total":27300000000}},
			{"id":"handy-computer/parakeet-ultra-gguf","downloads":3800000,"gguf":{"total":627300000}}
		]`)
	}))
	defer srv.Close()

	fits, err := SearchGGUF(context.Background(), srv.Client(), srv.URL, "", []string{"A100", "T4"}, nil, 10)
	if err != nil {
		t.Fatalf("SearchGGUF err: %v", err)
	}
	if len(fits) != 1 || fits[0].Model.ID != "org/Qwen3-27B-GGUF" {
		t.Fatalf("expected non-LLM audio/ASR filtered out, got %+v", fits)
	}

	if got := NormalizeRepoInput("https://huggingface.co/org/Custom-LLM-GGUF/tree/main/Q4"); got != "org/Custom-LLM-GGUF" {
		t.Fatalf("NormalizeRepoInput = %q", got)
	}
	one, err := FetchRepo(context.Background(), srv.Client(), srv.URL, "https://huggingface.co/org/Custom-LLM-GGUF", "A100", nil)
	if err != nil || one.Model.Q4Bytes != 137073273280 || one.BestGPU != "A100" {
		t.Fatalf("FetchRepo = (%+v, %v)", one, err)
	}
}
