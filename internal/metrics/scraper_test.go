package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseMetrics(t *testing.T) {
	tests := []struct {
		name      string
		payload   string
		want      WorkerMetrics
		wantError bool
	}{
		{
			name: "connected and idle",
			payload: strings.Join([]string{
				"# HELP cursor_self_hosted_worker_connected Whether the worker is connected",
				"# TYPE cursor_self_hosted_worker_connected gauge",
				"cursor_self_hosted_worker_connected 1",
				"# HELP cursor_self_hosted_worker_session_active Whether a session is running",
				"# TYPE cursor_self_hosted_worker_session_active gauge",
				"cursor_self_hosted_worker_session_active 0",
			}, "\n"),
			want: WorkerMetrics{Connected: true, SessionActive: false},
		},
		{
			name: "connected and busy with labels and timestamp",
			payload: strings.Join([]string{
				"cursor_self_hosted_worker_connected{worker=\"alpha\"} 1 1700000000",
				"cursor_self_hosted_worker_session_active{worker=\"alpha\",pool=\"default\"} 1.0",
			}, "\n"),
			want: WorkerMetrics{Connected: true, SessionActive: true},
		},
		{
			name: "disconnected and idle",
			payload: strings.Join([]string{
				"cursor_self_hosted_worker_connected 0",
				"cursor_self_hosted_worker_session_active 0",
			}, "\n"),
			want: WorkerMetrics{Connected: false, SessionActive: false},
		},
		{
			name:      "missing worker metrics",
			payload:   "go_goroutines 42\nprocess_cpu_seconds_total 0.5\n",
			wantError: true,
		},
		{
			name:      "invalid float value",
			payload:   "cursor_self_hosted_worker_session_active not_a_number\n",
			wantError: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMetrics(strings.NewReader(tc.payload))
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected error, got nil (metrics=%+v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestHTTPScraper(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("cursor_self_hosted_worker_connected 1\ncursor_self_hosted_worker_session_active 1\n"))
		}))
		defer srv.Close()

		scraper := NewHTTPScraper(2 * time.Second)
		got, err := scraper.Scrape(context.Background(), srv.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !got.Connected || !got.SessionActive {
			t.Fatalf("got %+v, want Connected=true SessionActive=true", got)
		}
	})

	t.Run("non-200 status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		scraper := NewHTTPScraper(2 * time.Second)
		if _, err := scraper.Scrape(context.Background(), srv.URL); err == nil {
			t.Fatal("expected error for 503 response, got nil")
		}
	})
}
