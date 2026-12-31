package director

import (
	"context"
	"errors"
	"fmt"
)

// Hook is the reconciler's goal director hook (reconcile.Director): ticks through Ticker, measures
// through Measurer.
type Hook struct {
	Ticker   Ticker
	Measurer Measurer
}

// Tick starts the tick a planned (Ticker.Start).
func (h Hook) Tick(ctx context.Context, a Action) (string, error) { return h.Ticker.Start(ctx, a) }

// Collect collects goal slug's ended tick (Ticker.Collect).
func (h Hook) Collect(ctx context.Context, slug string) (string, error) {
	return h.Ticker.Collect(ctx, slug)
}

// Measure starts goal slug's measure (Measurer.Start); one already running is no error.
func (h Hook) Measure(ctx context.Context, slug string) (string, error) {
	rec, err := h.Measurer.Start(ctx, slug)
	if errors.Is(err, ErrMeasuring) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("measure of %s started in %s", short(rec.Head), rec.Terminal), nil
}
