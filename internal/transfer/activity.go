package transfer

import (
	"context"
	"io"
	"net/http"
	"time"
)

// HTTPStream replaces the short signaling deadlines for a single file. The
// timer is refreshed by each read, including reads feeding a blocked writer.
// Interrupt both directions on cancellation so stalled socket I/O unblocks.
func HTTPStream(parent context.Context, w http.ResponseWriter) (context.Context, func(io.Reader) io.Reader, func(), error) {
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(time.Time{}); err != nil {
		return nil, nil, nil, err
	}
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		return nil, nil, nil, err
	}
	ctx, wrap, stop := WithActivityTimeout(parent)
	done := make(chan struct{})
	cancelIO := context.AfterFunc(ctx, func() {
		defer close(done)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
	})
	return ctx, wrap, func() {
		if !cancelIO() {
			<-done
		}
		stop()
	}, nil
}

// WithActivityTimeout cancels a stream after an uninterrupted period with no
// data read. The returned function wraps the reader, and stop releases the timer.
func WithActivityTimeout(parent context.Context) (ctx context.Context, wrap func(io.Reader) io.Reader, stop func()) {
	ctx, cancel := context.WithCancel(parent)
	timer := time.AfterFunc(Timeout, cancel)
	wrap = func(reader io.Reader) io.Reader {
		return activityReader{reader: reader, ctx: ctx, timer: timer}
	}
	stop = func() {
		cancel()
		timer.Stop()
	}
	return ctx, wrap, stop
}

type activityReader struct {
	reader io.Reader
	ctx    context.Context
	timer  *time.Timer
}

func (r activityReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(data)
	if n > 0 && r.ctx.Err() == nil {
		r.timer.Reset(Timeout)
	}
	return n, err
}
