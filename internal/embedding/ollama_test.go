package embedding

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOllamaEmbedValidatesDimensionAndFiniteValues(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"dimension", `{"embedding":[1]}`, "dimension 1, want 2"},
		{"nonfinite", `{"embedding":[1,"NaN"]}`, "decode error"},
		{"float32 overflow", `{"embedding":[1e39,2]}`, "decode error"},
		{"valid", `{"embedding":[1,2]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewOllama(OllamaConfig{BaseURL: srv.URL, Dimensions: 2}).Embed(context.Background(), "x")
			if tc.want == "" && err != nil {
				t.Fatalf("unexpected error = %v", err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestOllamaEmbedBoundsResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"success", `{"embedding":[1,2],"padding":"` + strings.Repeat("x", 16<<20) + `"}`, http.StatusOK},
		{"error", strings.Repeat("x", 1<<20+1), http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewOllama(OllamaConfig{BaseURL: srv.URL, Dimensions: 2}).Embed(context.Background(), "x")
			if err == nil || !strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
