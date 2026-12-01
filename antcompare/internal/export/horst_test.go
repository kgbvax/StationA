package export

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

type horstServer struct {
	mu      sync.Mutex
	queries []string
	handler func(call string, t0, t1 int64, n int, w http.ResponseWriter)
	n       int
}

func (h *horstServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	t0, _ := strconv.ParseInt(q.Get("t0"), 10, 64)
	t1, _ := strconv.ParseInt(q.Get("t1"), 10, 64)
	h.mu.Lock()
	h.n++
	n := h.n
	h.queries = append(h.queries, q.Get("qth"))
	h.mu.Unlock()
	h.handler(q.Get("qth"), t0, t1, n, w)
}

func writeSpots(w http.ResponseWriter, truncated bool, spots ...HorstSpot) {
	_ = json.NewEncoder(w).Encode(historyResponse{Truncated: truncated, Spots: spots})
}

func noSleep(slept *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error { *slept = append(*slept, d); return nil }
}

func TestHorstRetriesWithBackoff(t *testing.T) {
	srv := &horstServer{handler: func(_ string, _, _ int64, n int, w http.ResponseWriter) {
		switch n {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			writeSpots(w, false, HorstSpot{T: 5, Sender: "DL9ET"})
		}
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	var slept []time.Duration
	h := Horst{Base: ts.URL, Sleep: noSleep(&slept)}
	spots, err := h.History(context.Background(), "DL9ET", time.Unix(0, 0), time.Unix(600, 0))
	if err != nil || len(spots) != 1 {
		t.Fatalf("%v %v", spots, err)
	}
	if len(slept) != 2 || slept[0] != 2*time.Second || slept[1] != 30*time.Second {
		t.Errorf("sleeps %v (want 2 s, then Retry-After 30 s)", slept)
	}
}

func TestHorstGivesUpAfterTheRetries(t *testing.T) {
	srv := &horstServer{handler: func(_ string, _, _ int64, _ int, w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) }}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	var slept []time.Duration
	h := Horst{Base: ts.URL, Sleep: noSleep(&slept), Retries: 3}
	if _, err := h.History(context.Background(), "X", time.Unix(0, 0), time.Unix(60, 0)); err == nil {
		t.Fatal("no error")
	}
	if srv.n != 4 || len(slept) != 3 || slept[2] != 8*time.Second {
		t.Errorf("requests %d sleeps %v", srv.n, slept)
	}
	// A client error is not retried.
	srv2 := &horstServer{handler: func(_ string, _, _ int64, _ int, w http.ResponseWriter) { w.WriteHeader(http.StatusBadRequest) }}
	ts2 := httptest.NewServer(srv2)
	defer ts2.Close()
	if _, err := (Horst{Base: ts2.URL, Sleep: noSleep(&slept)}).History(context.Background(), "X", time.Unix(0, 0), time.Unix(60, 0)); err == nil || srv2.n != 1 {
		t.Errorf("err %v requests %d", err, srv2.n)
	}
}

// A truncated answer is fetched again as halves of the window; the result is the whole set.
func TestHorstHalvesATruncatedWindow(t *testing.T) {
	all := make([]HorstSpot, 0, 40)
	for i := 0; i < 40; i++ {
		all = append(all, HorstSpot{T: int64(i * 15), SNR: i, Sender: "DL9ET", Receiver: "R" + strconv.Itoa(i), Band: "40m"})
	}
	inWindow := func(t0, t1 int64) []HorstSpot {
		var out []HorstSpot
		for _, s := range all {
			if s.T >= t0 && s.T <= t1 {
				out = append(out, s)
			}
		}
		return out
	}
	srv := &horstServer{handler: func(_ string, t0, t1 int64, _ int, w http.ResponseWriter) {
		s := inWindow(t0, t1)
		if len(s) > 12 { // the server's cap
			writeSpots(w, true, s[:12]...)
			return
		}
		writeSpots(w, false, s...)
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	h := Horst{Base: ts.URL}
	spots, err := h.History(context.Background(), "DL9ET", time.Unix(0, 0), time.Unix(600, 0))
	if err != nil || len(spots) != 40 {
		t.Fatalf("got %d spots, err %v (queries %d)", len(spots), err, srv.n)
	}
	if srv.n < 5 {
		t.Errorf("only %d queries", srv.n)
	}

	// A window that stays truncated down to a minute comes back partial with an error.
	srv2 := &horstServer{handler: func(_ string, _, _ int64, _ int, w http.ResponseWriter) {
		writeSpots(w, true, HorstSpot{T: 1, Sender: "DL9ET"})
	}}
	ts2 := httptest.NewServer(srv2)
	defer ts2.Close()
	spots, err = Horst{Base: ts2.URL}.History(context.Background(), "DL9ET", time.Unix(0, 0), time.Unix(240, 0))
	if err == nil || len(spots) != 1 {
		t.Errorf("spots %d err %v", len(spots), err)
	}
}

func TestHorstCallsOneQueryOrFallback(t *testing.T) {
	withP := HorstSpot{T: 1, Sender: "DL9ET/P", Receiver: "W1AW"}
	plain := HorstSpot{T: 2, Sender: "DL9ET", Receiver: "W1AW"}
	secondOnly := HorstSpot{T: 3, Sender: "DL9ET/P", Receiver: "K1ABC"}
	mk := func(first []HorstSpot, second []HorstSpot) (*httptest.Server, *horstServer) {
		srv := &horstServer{handler: func(call string, _, _ int64, _ int, w http.ResponseWriter) {
			if call == "DL9ET/P" {
				writeSpots(w, false, second...)
				return
			}
			writeSpots(w, false, first...)
		}}
		return httptest.NewServer(srv), srv
	}
	t0, t1 := time.Unix(0, 0), time.Unix(600, 0)
	calls := []string{"DL9ET", "DL9ET/P"}

	// matchCall: the query for call A already returns the /P spots: one query.
	ts, srv := mk([]HorstSpot{plain, withP}, nil)
	spots, err := Horst{Base: ts.URL}.Calls(context.Background(), calls, true, t0, t1)
	ts.Close()
	if err != nil || len(spots) != 2 || len(srv.queries) != 1 {
		t.Errorf("one query: %d spots, queries %v, %v", len(spots), srv.queries, err)
	}
	// No /P spot although the run sent /P: the second call is asked too, and the answers merge.
	ts, srv = mk([]HorstSpot{plain}, []HorstSpot{secondOnly, plain})
	spots, err = Horst{Base: ts.URL}.Calls(context.Background(), calls, true, t0, t1)
	ts.Close()
	if err != nil || len(spots) != 2 || len(srv.queries) != 2 || srv.queries[1] != "DL9ET/P" {
		t.Errorf("fallback: %d spots, queries %v, %v", len(spots), srv.queries, err)
	}
	// The run never sent /P: no second query.
	ts, srv = mk([]HorstSpot{plain}, []HorstSpot{secondOnly})
	spots, _ = Horst{Base: ts.URL}.Calls(context.Background(), calls, false, t0, t1)
	ts.Close()
	if len(spots) != 1 || len(srv.queries) != 1 {
		t.Errorf("no B: %d spots, queries %v", len(spots), srv.queries)
	}
}

func TestHorstPing(t *testing.T) {
	ts := httptest.NewServer(&horstServer{handler: func(_ string, _, _ int64, _ int, w http.ResponseWriter) { writeSpots(w, false) }})
	if err := (Horst{Base: ts.URL}).Ping(context.Background()); err != nil {
		t.Error(err)
	}
	ts.Close()
	if err := (Horst{Base: ts.URL}).Ping(context.Background()); err == nil {
		t.Error("closed server answered")
	}
}

func TestHorstCallsQueriesTheBaseCall(t *testing.T) {
	a := HorstSpot{T: 1, Sender: "DL9ET/A", Receiver: "W1AW"}
	b := HorstSpot{T: 2, Sender: "DL9ET/B", Receiver: "W1AW"}
	srv := &horstServer{handler: func(call string, _, _ int64, _ int, w http.ResponseWriter) {
		if call == "DL9ET" {
			writeSpots(w, false, a, b)
			return
		}
		writeSpots(w, false)
	}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	spots, err := Horst{Base: ts.URL}.Calls(context.Background(), []string{"DL9ET/A", "DL9ET/B"}, true, time.Unix(0, 0), time.Unix(600, 0))
	if err != nil || len(spots) != 2 || len(srv.queries) != 1 || srv.queries[0] != "DL9ET" {
		t.Errorf("%d spots, queries %v, %v", len(spots), srv.queries, err)
	}
}

func TestBaseCall(t *testing.T) {
	for in, want := range map[string]string{"DL9ET/A": "DL9ET", "dl9et/b": "DL9ET", "DL9ET": "DL9ET", "PA/DL9ET": "DL9ET", "DL9ET/P": "DL9ET"} {
		if got := BaseCall(in); got != want {
			t.Errorf("BaseCall(%q) = %q, want %q", in, got, want)
		}
	}
}
