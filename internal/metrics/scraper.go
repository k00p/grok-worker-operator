package metrics

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	MetricConnected     = "cursor_self_hosted_worker_connected"
	MetricSessionActive = "cursor_self_hosted_worker_session_active"
)

// WorkerMetrics holds the parsed worker status metrics scraped from /metrics.
type WorkerMetrics struct {
	Connected     bool
	SessionActive bool
}

// Scraper fetches and parses worker metrics from a Prometheus metrics URL.
type Scraper interface {
	Scrape(ctx context.Context, endpoint string) (WorkerMetrics, error)
}

// HTTPScraper scrapes Prometheus text metrics over HTTP.
type HTTPScraper struct {
	Client *http.Client
}

// NewHTTPScraper returns an HTTPScraper with a default timeout.
func NewHTTPScraper(timeout time.Duration) *HTTPScraper {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HTTPScraper{
		Client: &http.Client{Timeout: timeout},
	}
}

// Scrape performs an HTTP GET against endpoint and parses the worker metrics.
func (s *HTTPScraper) Scrape(ctx context.Context, endpoint string) (WorkerMetrics, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return WorkerMetrics{}, fmt.Errorf("build metrics request: %w", err)
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return WorkerMetrics{}, fmt.Errorf("scrape metrics %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return WorkerMetrics{}, fmt.Errorf("scrape metrics %s: unexpected HTTP status %d", endpoint, resp.StatusCode)
	}
	return ParseMetrics(resp.Body)
}

// ParseMetrics extracts worker connectivity and active-session flags from Prometheus text exposition format.
func ParseMetrics(r io.Reader) (WorkerMetrics, error) {
	var out WorkerMetrics
	var sawConnected, sawSession bool

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		name, valStr, ok := splitSampleLine(line)
		if !ok {
			continue
		}

		switch name {
		case MetricConnected:
			v, err := strconv.ParseFloat(valStr, 64)
			if err != nil {
				return WorkerMetrics{}, fmt.Errorf("parse %s value %q: %w", MetricConnected, valStr, err)
			}
			out.Connected = v > 0
			sawConnected = true
		case MetricSessionActive:
			v, err := strconv.ParseFloat(valStr, 64)
			if err != nil {
				return WorkerMetrics{}, fmt.Errorf("parse %s value %q: %w", MetricSessionActive, valStr, err)
			}
			out.SessionActive = v > 0
			sawSession = true
		}
	}
	if err := scanner.Err(); err != nil {
		return WorkerMetrics{}, fmt.Errorf("read metrics body: %w", err)
	}
	if !sawConnected && !sawSession {
		return WorkerMetrics{}, fmt.Errorf("worker metrics %q and %q not found in payload", MetricConnected, MetricSessionActive)
	}
	return out, nil
}

// splitSampleLine parses a Prometheus text sample line into metric name and numeric value string.
func splitSampleLine(line string) (name string, value string, ok bool) {
	// Handle optional label set: metric_name{label="val"} 1 [timestamp]
	if braceStart := strings.IndexByte(line, '{'); braceStart >= 0 {
		braceEnd := strings.IndexByte(line[braceStart:], '}')
		if braceEnd < 0 {
			return "", "", false
		}
		name = strings.TrimSpace(line[:braceStart])
		rest := strings.TrimSpace(line[braceStart+braceEnd+1:])
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return "", "", false
		}
		return name, fields[0], true
	}

	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", "", false
	}
	return fields[0], fields[1], true
}
