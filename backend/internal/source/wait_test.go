package source

import (
	"context"
	"testing"
	"time"
)

func TestReportWait(t *testing.T) {
	ReportWait(t.Context(), time.Now()) // no reporter: nothing happens

	var got []time.Time
	ctx := WithWaitReporter(t.Context(), func(until time.Time) { got = append(got, until) })
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	until := time.Date(2026, 11, 22, 14, 5, 0, 0, time.UTC)
	ReportWait(ctx, until)
	ReportWait(ctx, time.Time{})
	if len(got) != 2 || !got[0].Equal(until) || !got[1].IsZero() {
		t.Errorf("reported %v, want %v then the zero time", got, until)
	}
}
