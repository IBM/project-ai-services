package httpproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/project-ai-services/ai-services/internal/pkg/logger"
)

func TestExec_RequestID(t *testing.T) {
	tests := []struct {
		name    string
		ctx     context.Context
		headers map[string]string
		want    string
	}{
		{
			name: "forwards request ID from context",
			ctx:  context.WithValue(context.Background(), logger.RequestIDKey, "req-123"),
			want: "req-123",
		},
		{
			name:    "explicit header wins over context",
			ctx:     context.WithValue(context.Background(), logger.RequestIDKey, "req-123"),
			headers: map[string]string{"X-Request-ID": "explicit"},
			want:    "explicit",
		},
		{
			name: "no header when context has no request ID",
			ctx:  context.Background(),
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("X-Request-ID")
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			if _, err := Exec(tt.ctx, http.MethodGet, srv.URL, tt.headers, nil); err != nil {
				t.Fatalf("Exec() error = %v", err)
			}

			if got != tt.want {
				t.Errorf("X-Request-ID = %q, want %q", got, tt.want)
			}
		})
	}
}
