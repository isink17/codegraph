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
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewOllama(OllamaConfig{BaseURL: srv.URL, Dimensions: 2}).Embed(context.Background(), "x")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
