package sender

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kelops-metrics-agent/internal/metric"
)

type logSink struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSink) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logSink) contains(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.lines {
		if strings.Contains(s, substr) {
			return true
		}
	}
	return false
}

func newSender(url string, logs *logSink, mutate func(*Options)) *Sender {
	o := Options{Endpoint: url, APIKey: "klp_test", ProjectID: "proj", Timeout: 2 * time.Second, Logf: logs.logf}
	if mutate != nil {
		mutate(&o)
	}
	return New(o)
}

func pt(name string, v float64) metric.Point {
	return metric.Point{Time: time.Now(), Name: name, Value: v, Host: "h1", Type: metric.TypeGauge}
}

func TestFlush_Success(t *testing.T) {
	var gotAuth, gotCT, gotUA string
	var body struct {
		ProjectID string `json:"project_id"`
		Metrics   []struct {
			Timestamp string            `json:"timestamp"`
			Name      string            `json:"name"`
			Value     float64           `json:"value"`
			Host      string            `json:"host"`
			Type      string            `json:"type"`
			Labels    map[string]string `json:"labels"`
			Unit      string            `json:"unit"`
		} `json:"metrics"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCT, gotUA = r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.Header.Get("User-Agent")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"accepted":2,"rejected":0}`))
	}))
	defer srv.Close()

	logs := &logSink{}
	s := newSender(srv.URL, logs, func(o *Options) { o.UserAgent = "kelops-metrics-agent/test" })
	s.Add(metric.Point{
		Time: time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC), Name: "disk.free_percent", Value: 31.5,
		Host: "api-1", Type: metric.TypeGauge, Labels: map[string]string{"mount": "/"}, Unit: "%",
	}, pt("cpu.percent", 40))

	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if s.Pending() != 0 {
		t.Fatalf("queue is not empty: %d", s.Pending())
	}
	if gotAuth != "Bearer klp_test" || gotCT != "application/json" || gotUA != "kelops-metrics-agent/test" {
		t.Fatalf("headers: auth=%q ct=%q ua=%q", gotAuth, gotCT, gotUA)
	}
	if body.ProjectID != "proj" || len(body.Metrics) != 2 {
		t.Fatalf("request body: %+v", body)
	}
	m := body.Metrics[0]
	if m.Name != "disk.free_percent" || m.Value != 31.5 || m.Host != "api-1" || m.Type != "gauge" ||
		m.Labels["mount"] != "/" || m.Unit != "%" || m.Timestamp != "2026-11-27T12:00:00Z" {
		t.Fatalf("metric in the request: %+v", m)
	}
}

func TestFlush_PartialRejectionIsLogged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"accepted":1,"rejected":1,"error":{"code":"ITEMS_REJECTED","message":"metrics[1]: value is required"}}`))
	}))
	defer srv.Close()
	logs := &logSink{}
	s := newSender(srv.URL, logs, nil)
	s.Add(pt("a", 1), pt("b", 2))
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if !logs.contains("value is required") {
		t.Fatalf("the rejection reason must be logged: %v", logs.lines)
	}
	if s.Pending() != 0 {
		t.Fatal("nothing to retry after a partial acceptance")
	}
}

func TestFlush_RetryKeepsPointsAndHonorsRetryAfter(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"OVERLOADED","message":"Server is overloaded, retry later"}}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"accepted":2,"rejected":0}`))
	}))
	defer srv.Close()

	logs := &logSink{}
	s := newSender(srv.URL, logs, nil)
	s.Add(pt("a", 1), pt("b", 2))

	if err := s.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected a 503 error, got %v", err)
	}
	if s.Pending() != 2 {
		t.Fatalf("points must stay in the queue, there are %d", s.Pending())
	}
	if s.backoff != 7*time.Second {
		t.Fatalf("backoff = %s, expected 7s from Retry-After", s.backoff)
	}
	if !logs.contains("send failed") {
		t.Fatalf("log: %v", logs.lines)
	}

	fail.Store(false)
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if s.Pending() != 0 || s.backoff != 0 {
		t.Fatalf("after success the queue and backoff are reset: pending=%d backoff=%s", s.Pending(), s.backoff)
	}
	if !logs.contains("connection restored") {
		t.Fatalf("log: %v", logs.lines)
	}
}

func TestFlush_BackoffGrowsAndIsCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	s := newSender(srv.URL, &logSink{}, nil)
	s.Add(pt("a", 1))
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for i, w := range want {
		_ = s.Flush(context.Background())
		if s.backoff != w {
			t.Fatalf("attempt %d: backoff = %s, expected %s", i+1, s.backoff, w)
		}
	}
	for i := 0; i < 10; i++ {
		_ = s.Flush(context.Background())
	}
	if s.backoff != maxBackoff {
		t.Fatalf("backoff = %s, expected the cap %s", s.backoff, maxBackoff)
	}
}

func TestFlush_BadRequestDropsPoints(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"success":false,"accepted":0,"rejected":1,"error":{"code":"VALIDATION_FAILED","message":"metrics[0]: value is required"}}`))
	}))
	defer srv.Close()
	logs := &logSink{}
	s := newSender(srv.URL, logs, nil)
	s.Add(pt("a", 1))
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if s.Pending() != 0 || calls.Load() != 1 {
		t.Fatalf("pending=%d calls=%d: retrying a 400 request is pointless", s.Pending(), calls.Load())
	}
	if !logs.contains("dropping 1 points") || !logs.contains("VALIDATION_FAILED") {
		t.Fatalf("log: %v", logs.lines)
	}
}

func TestFlush_UnauthorizedKeepsPoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"INVALID_API_KEY","message":"bad key"}}`))
	}))
	defer srv.Close()
	s := newSender(srv.URL, &logSink{}, nil)
	s.Add(pt("a", 1))
	err := s.Flush(context.Background())
	if err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("error = %v", err)
	}
	if s.Pending() != 1 {
		t.Fatal("on 401 the points stay in the queue (the key can be fixed)")
	}
}

func TestFlush_NetworkErrorKeepsPoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nobody listens on this address any more
	s := newSender(url, &logSink{}, nil)
	s.Add(pt("a", 1))
	if err := s.Flush(context.Background()); err == nil {
		t.Fatal("expected a network error")
	}
	if s.Pending() != 1 {
		t.Fatal("on a network error the points stay in the queue")
	}
}

func TestFlush_ExpiredPointsAreDropped(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"accepted":1,"rejected":0}`))
	}))
	defer srv.Close()
	logs := &logSink{}
	s := newSender(srv.URL, logs, func(o *Options) { o.MaxAge = time.Minute })
	old := pt("old", 1)
	old.Time = time.Now().Add(-2 * time.Minute)
	s.Add(old)
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if calls.Load() != 0 || !logs.contains("older than") {
		t.Fatalf("calls=%d log=%v: expired points are not sent", calls.Load(), logs.lines)
	}
}

func TestAdd_BufferCapDropsOldest(t *testing.T) {
	logs := &logSink{}
	s := newSender("http://unused.invalid", logs, func(o *Options) { o.MaxPoints = 3 })
	for i := 1; i <= 5; i++ {
		s.Add(pt(fmt.Sprintf("p%d", i), float64(i)))
	}
	if s.Pending() != 3 || s.queue[0].Name != "p3" || s.queue[2].Name != "p5" {
		t.Fatalf("pending=%d queue=%+v", s.Pending(), s.queue)
	}
	if !logs.contains("dropped 1 oldest") {
		t.Fatalf("log: %v", logs.lines)
	}
}

func TestAdd_IgnoresNonFiniteValues(t *testing.T) {
	s := newSender("http://unused.invalid", &logSink{}, nil)
	s.Add(pt("nan", math.NaN()), pt("inf", math.Inf(1)), pt("ok", 1))
	if s.Pending() != 1 || s.queue[0].Name != "ok" {
		t.Fatalf("queue=%+v", s.queue)
	}
}

func TestFlush_SplitsIntoBatches(t *testing.T) {
	var sizes []int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Metrics []json.RawMessage `json:"metrics"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		sizes = append(sizes, len(b.Metrics))
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"accepted":%d,"rejected":0}`, len(b.Metrics))))
	}))
	defer srv.Close()
	s := newSender(srv.URL, &logSink{}, nil)
	for i := 0; i < 2500; i++ {
		s.Add(pt("m", float64(i)))
	}
	if err := s.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sizes) != 3 || sizes[0] != 1000 || sizes[1] != 1000 || sizes[2] != 500 {
		t.Fatalf("batch sizes: %v", sizes)
	}
}

func TestSendNow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success":true,"accepted":1,"rejected":0}`))
	}))
	defer srv.Close()
	s := newSender(srv.URL, &logSink{}, nil)
	acc, rej, _, err := s.SendNow(context.Background(), []metric.Point{pt("a", 1)})
	if err != nil || acc != 1 || rej != 0 {
		t.Fatalf("acc=%d rej=%d err=%v", acc, rej, err)
	}
	if _, _, _, err := s.SendNow(context.Background(), nil); err == nil {
		t.Fatal("an empty list must be an error")
	}
	if s.Pending() != 0 {
		t.Fatal("SendNow does not use the queue")
	}
}

func TestSendNow_ValidationError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"success":false,"accepted":0,"rejected":1,"error":{"code":"VALIDATION_FAILED","message":"metrics[0]: bad"}}`))
	}))
	defer srv.Close()
	s := newSender(srv.URL, &logSink{}, nil)
	_, _, msg, err := s.SendNow(context.Background(), []metric.Point{pt("a", 1)})
	if err == nil || !strings.Contains(msg, "metrics[0]: bad") {
		t.Fatalf("msg=%q err=%v", msg, err)
	}
}
