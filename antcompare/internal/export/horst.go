package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultHorstURL is the public horstreporter instance (PSKReporter archive).
const DefaultHorstURL = "https://horstreporter.kgbvax.net"

// maxSpan is horstreporter's /api/history window cap.
const maxSpan = 24 * time.Hour

// minWindow is the smallest window the fetch halves a truncated answer down to.
const minWindow = time.Minute

// HorstSpot is one /api/history spot. Locator is the far end relative to qth.
type HorstSpot struct {
	T               int64   `json:"t"`
	Lat             float64 `json:"lat"`
	Lng             float64 `json:"lng"`
	SNR             int     `json:"snr"`
	Locator         string  `json:"locator"`
	ReporterLocator string  `json:"reporterLocator"`
	SourceType      string  `json:"sourceType"`
	Band            string  `json:"band"`
	Sender          string  `json:"sender"`
	Receiver        string  `json:"receiver"`
}

type historyResponse struct {
	Truncated bool        `json:"truncated"`
	Spots     []HorstSpot `json:"spots"`
}

// Horst is a horstreporter client with retries and window halving.
type Horst struct {
	HC      *http.Client
	Base    string
	Retries int           // attempts after the first on HTTP 429/503 (default 4)
	Backoff time.Duration // first wait, doubled each time (default 2 s)
	// Sleep waits d (default: real time); tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
}

func (h Horst) sleep(ctx context.Context, d time.Duration) error {
	if h.Sleep != nil {
		return h.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (h Horst) client() *http.Client {
	if h.HC != nil {
		return h.HC
	}
	return &http.Client{Timeout: 45 * time.Second}
}

// errTruncated marks a window that horstreporter cut off.
var errTruncated = errors.New("horstreporter: response truncated")

// get fetches one window. It retries 429 and 503 with a growing wait (and honours
// Retry-After in seconds).
func (h Horst) get(ctx context.Context, call string, t0, t1 time.Time) (historyResponse, error) {
	q := url.Values{}
	q.Set("qth", call)
	q.Set("t0", strconv.FormatInt(t0.Unix(), 10))
	q.Set("t1", strconv.FormatInt(t1.Unix(), 10))
	q.Set("include_wspr", "false")
	q.Set("include_rbn", "false")
	q.Set("include_dxcluster", "false")
	u := strings.TrimRight(h.Base, "/") + "/api/history?" + q.Encode()
	retries, wait := h.Retries, h.Backoff
	if retries == 0 {
		retries = 4
	}
	if wait == 0 {
		wait = 2 * time.Second
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return historyResponse{}, err
		}
		resp, err := h.client().Do(req)
		if err != nil {
			return historyResponse{}, err
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			ra := resp.Header.Get("Retry-After")
			resp.Body.Close()
			if attempt >= retries {
				return historyResponse{}, fmt.Errorf("horstreporter: HTTP %d after %d attempts", resp.StatusCode, attempt+1)
			}
			d := wait << attempt
			if n, err := strconv.Atoi(ra); err == nil && n > 0 && time.Duration(n)*time.Second > d {
				d = time.Duration(n) * time.Second
			}
			if err := h.sleep(ctx, d); err != nil {
				return historyResponse{}, err
			}
			continue
		}
		var hr historyResponse
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return hr, fmt.Errorf("horstreporter: HTTP %d", resp.StatusCode)
		}
		err = json.NewDecoder(resp.Body).Decode(&hr)
		resp.Body.Close()
		if err != nil {
			return hr, fmt.Errorf("horstreporter: decode: %w", err)
		}
		return hr, nil
	}
}

// History gets the PSKReporter spots that involve call in [t0, t1]. A truncated
// answer is fetched again as two halves of the window (down to one minute); what
// still cannot be fetched whole comes back with an error and the partial spots.
func (h Horst) History(ctx context.Context, call string, t0, t1 time.Time) ([]HorstSpot, error) {
	if t1.Sub(t0) > maxSpan {
		return nil, fmt.Errorf("window %s exceeds the 24 h history cap", t1.Sub(t0))
	}
	hr, err := h.get(ctx, call, t0, t1)
	if err != nil {
		return nil, err
	}
	if !hr.Truncated {
		return hr.Spots, nil
	}
	if t1.Sub(t0) <= minWindow {
		return hr.Spots, fmt.Errorf("%w (%d spots in %s)", errTruncated, len(hr.Spots), t1.Sub(t0))
	}
	mid := t0.Add(t1.Sub(t0) / 2)
	a, errA := h.History(ctx, call, t0, mid)
	b, errB := h.History(ctx, call, mid.Add(time.Second), t1)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	spots := dedupe(append(a, b...))
	return spots, errors.Join(errA, errB)
}

// Calls gets the spots of the calls of a test: calls[0] is call A, calls[1] call B
// ("" = none), calls[2] (optional) the RX call, the configured call of WSJT-X. The
// first query is for the base call of call A (DL9ET for DL9ET/A): its receptions. The
// horstreporter archive matches calls exactly, so call A, call B (only if the run
// transmitted on it, expectB) and an RX call that is not the base call are queried
// on their own when they are missing, and the answers are merged.
func (h Horst) Calls(ctx context.Context, calls []string, expectB bool, t0, t1 time.Time) ([]HorstSpot, error) {
	if len(calls) == 0 || calls[0] == "" {
		return nil, errors.New("no call to query")
	}
	spots, err := h.History(ctx, BaseCall(calls[0]), t0, t1)
	if err != nil && spots == nil {
		return nil, err
	}
	for i, c := range calls {
		c = strings.ToUpper(c)
		if c == "" || (i == 1 && !expectB) || c == BaseCall(calls[0]) {
			continue
		}
		if i >= 2 { // the RX call (configured call of WSJT-X): its spots are receptions
			more, err2 := h.History(ctx, c, t0, t1)
			spots = dedupe(append(spots, more...))
			err = errors.Join(err, err2)
			continue
		}
		has := false
		for _, s := range spots {
			if strings.EqualFold(s.Sender, c) {
				has = true
				break
			}
		}
		if !has {
			more, err2 := h.History(ctx, c, t0, t1)
			spots = dedupe(append(spots, more...))
			err = errors.Join(err, err2)
		}
	}
	return spots, err
}

// QueryCalls is the calls argument of Calls for a session: call A, call B ("" for
// none) and, when WSJT-X's configured call is not the base call of call A, that RX
// call.
func QueryCalls(tl Timeline, callA, callB string) []string {
	out := []string{strings.ToUpper(callA), strings.ToUpper(callB)}
	if tl.HasCalls() {
		if rx := tl.RXCall(callA); rx != BaseCall(callA) {
			out = append(out, rx)
		}
	}
	if len(out) == 3 || out[1] != "" {
		return out
	}
	return out[:1]
}

// BaseCall is the call without a suffix after a slash (DL9ET for DL9ET/A). A
// prefix form such as PA/DL9ET keeps the longer part.
func BaseCall(call string) string {
	call = strings.ToUpper(strings.TrimSpace(call))
	a, b, ok := strings.Cut(call, "/")
	if !ok {
		return call
	}
	if len(b) > len(a) && !strings.Contains(b, "/") {
		return b
	}
	return a
}

// Ping checks that horstreporter answers.
func (h Horst) Ping(ctx context.Context) error {
	now := time.Now()
	_, err := h.get(ctx, "DL9ET", now.Add(-time.Minute), now)
	return err
}

func dedupe(in []HorstSpot) []HorstSpot {
	type key struct {
		t        int64
		snr      int
		snd, rcv string
		band     string
	}
	seen := make(map[key]bool, len(in))
	out := in[:0:0]
	for _, s := range in {
		k := key{s.T, s.SNR, s.Sender, s.Receiver, s.Band}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

// FetchHistory gets the PSKReporter spots that involve call in [t0, t1].
func FetchHistory(ctx context.Context, hc *http.Client, base, call string, t0, t1 time.Time) ([]HorstSpot, error) {
	return Horst{HC: hc, Base: base}.History(ctx, call, t0, t1)
}
