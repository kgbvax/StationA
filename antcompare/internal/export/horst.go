package export

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// DefaultHorstURL is the public horstreporter instance (PSKReporter archive).
const DefaultHorstURL = "https://horstreporter.kgbvax.net"

// maxSpan is horstreporter's /api/history window cap.
const maxSpan = 24 * time.Hour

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

// FetchHistory gets the PSKReporter spots that involve call in [t0, t1].
func FetchHistory(ctx context.Context, hc *http.Client, base, call string, t0, t1 time.Time) ([]HorstSpot, error) {
	if t1.Sub(t0) > maxSpan {
		return nil, fmt.Errorf("window %s exceeds the 24 h history cap", t1.Sub(t0))
	}
	q := url.Values{}
	q.Set("qth", call)
	q.Set("t0", strconv.FormatInt(t0.Unix(), 10))
	q.Set("t1", strconv.FormatInt(t1.Unix(), 10))
	q.Set("include_wspr", "false")
	q.Set("include_rbn", "false")
	q.Set("include_dxcluster", "false")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/history?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("horstreporter: HTTP %d", resp.StatusCode)
	}
	var hr historyResponse
	if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
		return nil, fmt.Errorf("horstreporter: decode: %w", err)
	}
	if hr.Truncated {
		return hr.Spots, fmt.Errorf("horstreporter: response truncated (%d spots)", len(hr.Spots))
	}
	return hr.Spots, nil
}
