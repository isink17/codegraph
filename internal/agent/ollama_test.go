package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOllamaLLMBoundsResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"valid", `{"response":"ok"}`, http.StatusOK, ""},
		{"oversize success", `{"response":"` + strings.Repeat("x", 4<<20) + `"}`, http.StatusOK, "exceeds"},
		{"oversize error", strings.Repeat("x", 1<<20+1), http.StatusBadGateway, "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			got, err := NewOllamaLLM(OllamaLLMConfig{BaseURL: srv.URL})(context.Background(), "x")
			if tc.want == "" {
				if err != nil || got != "ok" {
					t.Fatalf("got %q, err %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
