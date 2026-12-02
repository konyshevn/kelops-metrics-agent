// Package sender sends metric points to kelops-ingest: in batches, with an in-memory buffer and retries.
package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"kelops-metrics-agent/internal/metric"
)

const (
	maxBatch      = 1000 // ingest accepts up to 2000 items per request
	maxRetryAfter = 5 * time.Minute
	maxBackoff    = time.Minute
)

// Options holds the sender settings.
type Options struct {
	Endpoint   string
	APIKey     string
	ProjectID  string
	Timeout    time.Duration // timeout of a single request
	MaxAge     time.Duration // how long to keep unsent points
	MaxPoints  int           // buffer limit; the oldest points are evicted above it
	FlushEvery time.Duration
	UserAgent  string
	Logf       func(format string, args ...any)
	Client     *http.Client // optional: for tests
	Now        func() time.Time
}

type outcome int

const (
	outcomeSent    outcome = iota // accepted (possibly partially)
	outcomeDropped                // rejected for good, retrying is pointless
	outcomeRetry                  // temporary error, the points go back to the buffer
)

type result struct {
	outcome    outcome
	accepted   int
	rejected   int
	message    string
	retryAfter time.Duration
	err        error
}

type wirePoint struct {
	Timestamp string            `json:"timestamp"`
	Name      string            `json:"name"`
	Value     float64           `json:"value"`
	Host      string            `json:"host,omitempty"`
	Type      string            `json:"type,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	Unit      string            `json:"unit,omitempty"`
	Title     string            `json:"title,omitempty"`
}

type wireRequest struct {
	ProjectID string      `json:"project_id,omitempty"`
	Metrics   []wirePoint `json:"metrics"`
}

type ingestResponse struct {
	Accepted int `json:"accepted"`
	Rejected int `json:"rejected"`
	Error    *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Sender holds the queue of points and sends it.
type Sender struct {
	opt    Options
	client *http.Client

	mu      sync.Mutex
	queue   []metric.Point
	fails   int
	backoff time.Duration
	nextTry time.Time
}

// New creates a Sender; unset fields get default values.
func New(o Options) *Sender {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.MaxAge <= 0 {
		o.MaxAge = 10 * time.Minute
	}
	if o.MaxPoints <= 0 {
		o.MaxPoints = 50000
	}
	if o.FlushEvery <= 0 {
		o.FlushEvery = 5 * time.Second
	}
	if o.UserAgent == "" {
		o.UserAgent = "kelops-metrics-agent"
	}
	if o.Logf == nil {
		o.Logf = log.Printf
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	c := o.Client
	if c == nil {
		c = &http.Client{Timeout: o.Timeout}
	}
	return &Sender{opt: o, client: c}
}

// Add puts points into the queue. Non-numeric values are dropped.
func (s *Sender) Add(points ...metric.Point) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range points {
		if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) {
			continue
		}
		s.queue = append(s.queue, p)
	}
	s.trimLocked()
}

// Pending returns the number of points in the queue.
func (s *Sender) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

func (s *Sender) trimLocked() {
	if over := len(s.queue) - s.opt.MaxPoints; over > 0 {
		s.queue = s.queue[over:]
		s.opt.Logf("buffer is full: dropped %d oldest points", over)
	}
}

// take removes up to maxBatch points from the queue, dropping expired ones first.
func (s *Sender) take() []metric.Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := s.opt.Now().Add(-s.opt.MaxAge)
	i := 0
	for i < len(s.queue) && s.queue[i].Time.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.queue = s.queue[i:]
		s.opt.Logf("dropped %d unsent points older than %s", i, s.opt.MaxAge)
	}
	n := len(s.queue)
	if n > maxBatch {
		n = maxBatch
	}
	batch := make([]metric.Point, n)
	copy(batch, s.queue[:n])
	s.queue = s.queue[n:]
	return batch
}

// requeue puts an unsent batch back at the front of the queue.
func (s *Sender) requeue(batch []metric.Point) {
	s.mu.Lock()
	defer s.mu.Unlock()
	merged := make([]metric.Point, 0, len(batch)+len(s.queue))
	merged = append(merged, batch...)
	merged = append(merged, s.queue...)
	s.queue = merged
	s.trimLocked()
}

func (s *Sender) noteSuccess() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails > 0 {
		s.opt.Logf("connection restored after %d failed attempts", s.fails)
	}
	s.fails = 0
	s.backoff = 0
	s.nextTry = time.Time{}
}

func (s *Sender) noteFailure(res result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails++
	switch {
	case res.retryAfter > 0:
		s.backoff = min(res.retryAfter, maxRetryAfter)
	case s.backoff == 0:
		s.backoff = time.Second
	default:
		s.backoff = min(s.backoff*2, maxBackoff)
	}
	s.nextTry = s.opt.Now().Add(s.backoff)
	if s.fails == 1 || s.fails%12 == 0 {
		s.opt.Logf("send failed (%d in a row), %d points buffered, retry in %s: %v", s.fails, len(s.queue), s.backoff, res.err)
	}
}

// Run sends the queue on a timer until ctx is cancelled. After an error it waits for the backoff.
func (s *Sender) Run(ctx context.Context) {
	t := time.NewTicker(s.opt.FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		wait := s.opt.Now().Before(s.nextTry)
		s.mu.Unlock()
		if wait {
			continue
		}
		_ = s.Flush(ctx) // the error is already logged by noteFailure
	}
}

// Flush sends everything in the queue. On a temporary error the points stay in the queue
// and the error is returned.
func (s *Sender) Flush(ctx context.Context) error {
	for {
		batch := s.take()
		if len(batch) == 0 {
			return nil
		}
		res := s.post(ctx, batch)
		switch res.outcome {
		case outcomeSent:
			if res.rejected > 0 {
				s.opt.Logf("ingest rejected %d of %d points: %s", res.rejected, len(batch), res.message)
			}
			s.noteSuccess()
		case outcomeDropped:
			s.opt.Logf("dropping %d points: %v", len(batch), res.err)
		default:
			s.requeue(batch)
			s.noteFailure(res)
			return res.err
		}
	}
}

// SendNow sends points in one request, bypassing the queue (the push command).
func (s *Sender) SendNow(ctx context.Context, points []metric.Point) (accepted, rejected int, message string, err error) {
	if len(points) == 0 {
		return 0, 0, "", errors.New("nothing to send")
	}
	if len(points) > maxBatch {
		return 0, 0, "", fmt.Errorf("too many points: %d (max %d)", len(points), maxBatch)
	}
	res := s.post(ctx, points)
	if res.err != nil {
		return 0, res.rejected, res.message, res.err
	}
	return res.accepted, res.rejected, res.message, nil
}

func encode(projectID string, points []metric.Point) ([]byte, error) {
	req := wireRequest{ProjectID: projectID, Metrics: make([]wirePoint, 0, len(points))}
	for _, p := range points {
		req.Metrics = append(req.Metrics, wirePoint{
			Timestamp: p.Time.UTC().Format(time.RFC3339Nano),
			Name:      p.Name,
			Value:     p.Value,
			Host:      p.Host,
			Type:      p.Type,
			Labels:    p.Labels,
			Unit:      p.Unit,
			Title:     p.Title,
		})
	}
	return json.Marshal(req)
}

func (s *Sender) post(ctx context.Context, batch []metric.Point) result {
	body, err := encode(s.opt.ProjectID, batch)
	if err != nil {
		return result{outcome: outcomeDropped, err: fmt.Errorf("cannot encode points: %w", err)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.opt.Endpoint, bytes.NewReader(body))
	if err != nil {
		return result{outcome: outcomeDropped, err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.opt.APIKey)
	req.Header.Set("User-Agent", s.opt.UserAgent)

	resp, err := s.client.Do(req)
	if err != nil {
		return result{outcome: outcomeRetry, err: fmt.Errorf("request failed: %w", err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))

	var parsed ingestResponse
	_ = json.Unmarshal(raw, &parsed)
	msg := ""
	if parsed.Error != nil {
		msg = parsed.Error.Code + ": " + parsed.Error.Message
	}

	code := resp.StatusCode
	switch {
	case code >= 200 && code < 300:
		return result{outcome: outcomeSent, accepted: parsed.Accepted, rejected: parsed.Rejected, message: msg}
	case code == http.StatusBadRequest || code == http.StatusRequestEntityTooLarge:
		return result{
			outcome: outcomeDropped, rejected: len(batch), message: msg,
			err: fmt.Errorf("ingest rejected the request (HTTP %d) %s", code, msg),
		}
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return result{
			outcome: outcomeRetry, message: msg,
			err: fmt.Errorf("authorization failed (HTTP %d): check api_key %s", code, msg),
		}
	default:
		res := result{outcome: outcomeRetry, message: msg, err: fmt.Errorf("ingest returned HTTP %d %s", code, msg)}
		if sec, convErr := strconv.Atoi(resp.Header.Get("Retry-After")); convErr == nil && sec > 0 {
			res.retryAfter = time.Duration(sec) * time.Second
		}
		return res
	}
}
