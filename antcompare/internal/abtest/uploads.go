package abtest

import (
	"context"
	"log/slog"
	"time"

	"antcompare/internal/clock"
)

// Upload polling: PSKReporter uploads arrive up to about 10 minutes late.
const (
	uploadPoll    = 2 * time.Minute
	uploadMinWait = 4 * time.Minute
)

// WaitUploads polls horstreporter every 2 minutes until the number of spots of the
// window is the same twice in a row (and at least 4 minutes have passed), or until
// max has passed. It returns the last count. max <= 0 does nothing.
func WaitUploads(ctx context.Context, clk clock.Clock, f Fetcher, calls []string, expectB bool,
	t0, t1 time.Time, max time.Duration, log *slog.Logger) (int, error) {
	if max <= 0 {
		return 0, nil
	}
	start := clk.Now()
	prev, n := -1, 0
	for {
		spots, err := f.Fetch(ctx, calls, expectB, t0, t1)
		if err != nil && spots == nil {
			log.Warn("upload wait: fetch failed", "err", err)
		} else {
			n = len(spots)
			log.Info("upload wait", "spots", n, "waited", clk.Now().Sub(start).Round(time.Second))
			if n == prev && clk.Now().Sub(start) >= uploadMinWait {
				return n, nil
			}
			prev = n
		}
		left := max - clk.Now().Sub(start)
		if left <= 0 {
			return n, nil
		}
		if err := clk.Sleep(ctx, min(uploadPoll, left)); err != nil {
			return n, err
		}
	}
}
