package source

import (
	"context"
	"time"
)

type waitReporterKey struct{}

// WithWaitReporter returns a context whose work reports to f when the
// storage asks it to wait (ReportWait): what runs a transfer or a copy
// shows that it waits, not that it hangs.
func WithWaitReporter(ctx context.Context, f func(until time.Time)) context.Context {
	return context.WithValue(ctx, waitReporterKey{}, f)
}

// ReportWait tells whoever runs ctx that the storage asked to wait until
// then (a rate limit); the zero time: the waiting is over. Without a
// reporter it does nothing.
func ReportWait(ctx context.Context, until time.Time) {
	if f, ok := ctx.Value(waitReporterKey{}).(func(time.Time)); ok {
		f(until)
	}
}
