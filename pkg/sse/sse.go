// Package sse provides Server-Sent Events helpers for rux handlers.
//
// SSE is one of the simplest server-push protocols supported by every
// modern browser. This package wraps the wire-format and lifecycle so a
// handler only has to focus on producing events:
//
//	r.GET("/events", func(c *rux.Context) {
//	    _ = sse.Stream(c, nil, func(send sse.SendFunc, done <-chan struct{}) error {
//	        ticker := time.NewTicker(time.Second)
//	        defer ticker.Stop()
//	        for {
//	            select {
//	            case <-done:
//	                return nil
//	            case t := <-ticker.C:
//	                if err := send(sse.Event{Data: t.Format(time.RFC3339)}); err != nil {
//	                    return err
//	                }
//	            }
//	        }
//	    })
//	})
//
// Lifecycle hooks (auth, logging, metrics) plug in via the Hooks struct.
//
// Defaults: Stream, and StreamWith with nil options, send a leading
// ": connected\n\n" comment frame and no keepalives. Change that with
// Options.SendConnected and Options.KeepaliveInterval.
//
// Stream/StreamWith clear the response write deadline via
// http.ResponseController, so SSE works under server.Server's default
// WriteTimeout (30 s) without extra configuration. Proxy / NAT idle timeouts
// still apply: keep Options.KeepaliveInterval below them.
//
// See the "Server-Sent Events" section of the README for the full setup,
// timeout notes and the keyed-push Hub.
package sse

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gookit/rux/v2"
)

// Event is a single SSE message frame. Empty fields are omitted from
// the wire output, so the zero value Event{} encodes to a heartbeat
// (an empty data: line followed by the terminating blank line).
type Event struct {
	// ID populates the "id:" field. Browsers echo the last seen ID back
	// in the Last-Event-ID header on reconnect.
	ID string
	// Name populates the "event:" field — used by EventSource.addEventListener.
	Name string
	// Data is the event body. Multi-line values are split into one
	// "data:" line per segment as required by the SSE spec.
	Data string
	// Retry, when > 0, populates the "retry:" field (reconnection delay
	// in milliseconds). Typically only set on the first event.
	Retry int
}

// SendFunc writes an event to the active stream. Returns an error if
// the underlying write fails (usually because the client disconnected),
// or if a hook chose to abort.
type SendFunc func(Event) error

// Producer is the user callback driving an SSE stream. It receives a
// send function and a done channel — when done fires (typically because
// the client disconnected), the producer should return promptly.
//
// Returning a non-nil error is reported via Hooks.OnDisconnect.
type Producer func(send SendFunc, done <-chan struct{}) error

// Hooks are optional callbacks fired at well-defined points in the
// stream lifecycle. Any field may be nil. Hooks run on the handler
// goroutine, so they must not block indefinitely.
type Hooks struct {
	// OnConnect runs after the SSE headers are written but before any
	// event is emitted. Return a non-nil error to abort the stream —
	// OnDisconnect still fires with that error, but the producer is
	// never invoked. Typical uses: authentication, rate-limit checks,
	// channel subscription bookkeeping.
	OnConnect func(c *rux.Context) error

	// OnDisconnect runs exactly once after the stream ends, whether
	// from a clean producer return, OnConnect rejection, write error,
	// or client disconnect. reason is nil only on a clean producer
	// return. Typical uses: subscription cleanup, audit logging.
	OnDisconnect func(c *rux.Context, reason error)

	// OnSend runs before each event is written. Modify *e in place to
	// adjust the outgoing event; return a non-nil error to skip it
	// (the error is reported via OnError; the stream continues).
	// Typical uses: tagging events with a request ID, filtering, metrics.
	OnSend func(c *rux.Context, e *Event) error

	// OnError reports per-event encode/skip errors that do not terminate
	// the stream. Fatal errors (write failures, client gone) bypass this
	// and go directly to OnDisconnect.
	OnError func(c *rux.Context, err error)
}

// Options bundles configuration knobs and lifecycle Hooks for one
// Stream. Use StreamWith to consume; Stream is a thin wrapper around
// it for the common case.
type Options struct {
	// Hooks may be nil — equivalent to &Hooks{}.
	Hooks *Hooks

	// SendConnected, when true, emits a ": connected\n\n" comment frame
	// immediately after the SSE headers so the client can confirm the
	// stream opened end-to-end before any real event arrives. Defaults
	// to true via Stream(); set false on StreamWith if not desired.
	SendConnected bool

	// KeepaliveInterval, when > 0, makes Stream emit ": keepalive\n\n"
	// comment frames at this period in a background goroutine. SSE
	// spec says lines starting with ":" are ignored by clients, so
	// these frames keep idle proxies (nginx, ALB) from closing the
	// connection without polluting the event stream.
	//
	// Heartbeats address proxy / NAT idle timeouts only. The server-side
	// WriteTimeout is handled by StreamWith, which clears the write deadline
	// for the streamed response, so you do not have to set WriteTimeout = 0.
	KeepaliveInterval time.Duration
}

// ErrFlushNotSupported is returned by Stream when the underlying
// http.ResponseWriter does not implement http.Flusher (e.g. a buggy
// middleware wrapped it without preserving the interface).
var ErrFlushNotSupported = errors.New("sse: ResponseWriter does not support http.Flusher")

// unwrapWriter descends http.ResponseController-style Unwrap chains and returns
// the writer that actually backs the response. rux's own response writer
// implements http.Flusher, so capability checks must look at the real writer.
func unwrapWriter(w http.ResponseWriter) http.ResponseWriter {
	for i := 0; i < 16; i++ {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return w
		}
		next := u.Unwrap()
		if next == nil || next == w {
			return w
		}
		w = next
	}
	return w
}

// ErrEventSkipped is the sentinel returned by SendFunc when an OnSend
// hook chose to skip the event. Callers usually treat this as a non-fatal.
var ErrEventSkipped = errors.New("sse: event skipped by OnSend hook")

// Stream is the common-case entry: SendConnected=true, no keepalive.
// For keepalive or other tuning use StreamWith.
//
// Passing nil hooks is fine — equivalent to &Hooks{}.
func Stream(c *rux.Context, hooks *Hooks, producer Producer) error {
	return StreamWith(c, &Options{Hooks: hooks, SendConnected: true}, producer)
}

// StreamWith upgrades c to an SSE connection and drives producer with
// the supplied Options.
//
// Sequence:
//  1. Verify the writer supports Flusher (return ErrFlushNotSupported if not)
//  2. Call Hooks.OnConnect; if it returns an error, abort BEFORE any SSE
//     headers are sent — the hook is free to write its own error response
//     (e.g. http.Error(c.Resp, ..., 401)) using c.Resp directly.
//  3. Write SSE response headers and flush them so the client transitions
//     out of "connecting" state.
//  4. If opts.SendConnected, emit ": connected\n\n" comment frame.
//  5. If opts.KeepaliveInterval > 0, start a background ticker that emits
//     ": keepalive\n\n" comment frames; both heartbeat + producer share
//     a writer mutex so frames never interleave.
//  6. Run producer until it returns or the client disconnects; the
//     heartbeat goroutine stops when producer returns or done fires.
//  7. Call Hooks.OnDisconnect with the final error (nil on clean exit).
//
// Passing nil opts is fine — equivalent to &Options{SendConnected: true}.
func StreamWith(c *rux.Context, opts *Options, producer Producer) (retErr error) {
	if opts == nil {
		opts = &Options{SendConnected: true}
	}
	hooks := opts.Hooks
	if hooks == nil {
		hooks = &Hooks{}
	}

	rc := http.NewResponseController(c.Resp)

	// rux's response writer implements http.Flusher itself, so asserting on
	// c.Resp alone always succeeds. Descend the Unwrap chain and check the real
	// writer, otherwise a middleware that dropped the interface would show up as
	// a panic inside Flush instead of this error.
	if _, ok := unwrapWriter(c.Resp).(http.Flusher); !ok {
		retErr = ErrFlushNotSupported
		if hooks.OnDisconnect != nil {
			hooks.OnDisconnect(c, retErr)
		}
		return retErr
	}

	// OnConnect runs BEFORE we lock the status to 200, so a rejecting
	// hook can write its own 4xx/5xx error response via c.Resp.
	if hooks.OnConnect != nil {
		if err := hooks.OnConnect(c); err != nil {
			retErr = err
			if hooks.OnDisconnect != nil {
				hooks.OnDisconnect(c, retErr)
			}
			return retErr
		}
	}

	// A stream outlives any server-level WriteTimeout (server.New defaults to
	// 30s) and that timer bounds the whole response, so heartbeats cannot save
	// it. Clear the write deadline for this response only, which makes SSE work
	// under the default timeouts. Errors are ignored: writers that cannot carry
	// deadlines (httptest.ResponseRecorder) simply report ErrNotSupported.
	_ = rc.SetWriteDeadline(time.Time{})

	h := c.Resp.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// Disable buffering for nginx / envoy / etc. — without this, proxies
	// hold events back until the buffer fills, defeating the point of SSE.
	h.Set("X-Accel-Buffering", "no")
	c.Resp.WriteHeader(http.StatusOK)

	// Write zero bytes to push the deferred status down through rux's
	// responseWriter wrapper into the underlying http.ResponseWriter.
	// Without this, the wrapper holds the status in memory and Flush
	// issues its own implicit WriteHeader(200), then our first real
	// Write triggers a "superfluous WriteHeader" warning.
	if _, err := c.Resp.Write(nil); err != nil {
		retErr = err
		if hooks.OnDisconnect != nil {
			hooks.OnDisconnect(c, retErr)
		}
		return retErr
	}

	// Flush the headers immediately so the client transitions out of
	// "connecting" state even before the first event lands.
	_ = rc.Flush()

	// writeMu serializes writes to c.Resp: producer's send and the
	// keepalive goroutine both go through it so frames never interleave.
	var writeMu sync.Mutex

	// Helper: write raw bytes + flush, under the mutex.
	writeRaw := func(s string) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := io.WriteString(c.Resp, s); err != nil {
			return err
		}
		return rc.Flush()
	}

	if opts.SendConnected {
		if err := writeRaw(": connected\n\n"); err != nil {
			retErr = err
			if hooks.OnDisconnect != nil {
				hooks.OnDisconnect(c, retErr)
			}
			return retErr
		}
	}

	done := c.Req.Context().Done()

	// Keepalive ticker — stopped via stopKA when producer returns so the
	// goroutine doesn't outlive the request. We also Wait on it before
	// the handler returns so the goroutine can't touch the underlying
	// http.ResponseWriter after net/http has reclaimed it (would NPE
	// inside bufio.Writer.Flush).
	stopKA := make(chan struct{})
	var kaWG sync.WaitGroup
	if opts.KeepaliveInterval > 0 {
		kaWG.Add(1)
		go func() {
			defer kaWG.Done()
			t := time.NewTicker(opts.KeepaliveInterval)
			defer t.Stop()
			for {
				select {
				case <-stopKA:
					return
				case <-done:
					return
				case <-t.C:
					// Failures here just mean the client is gone; the
					// producer will notice via its own send() and return.
					_ = writeRaw(": keepalive\n\n")
				}
			}
		}()
	}

	send := func(e Event) error {
		if hooks.OnSend != nil {
			if err := hooks.OnSend(c, &e); err != nil {
				// Skip-but-continue: report via OnError, signal to producer.
				if hooks.OnError != nil {
					hooks.OnError(c, err)
				}
				return ErrEventSkipped
			}
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := writeEvent(c.Resp, e); err != nil {
			return err
		}
		return rc.Flush()
	}

	retErr = producer(send, done)
	close(stopKA)
	kaWG.Wait() // drain the heartbeat goroutine before the writer goes away

	if hooks.OnDisconnect != nil {
		hooks.OnDisconnect(c, retErr)
	}
	return retErr
}

// writeEvent serializes one Event to w in SSE wire format. Format:
//
//	id: <id>\n           (if ID non-empty)
//	event: <name>\n      (if Name non-empty)
//	retry: <ms>\n        (if Retry > 0)
//	data: <line1>\n      (one data: line per newline-separated segment)
//	data: <line2>\n
//	\n                   (terminating blank line marks frame boundary)
func writeEvent(w io.Writer, e Event) error {
	var b strings.Builder
	if e.ID != "" {
		b.WriteString("id: ")
		b.WriteString(e.ID)
		b.WriteByte('\n')
	}
	if e.Name != "" {
		b.WriteString("event: ")
		b.WriteString(e.Name)
		b.WriteByte('\n')
	}
	if e.Retry > 0 {
		b.WriteString("retry: ")
		b.WriteString(strconv.Itoa(e.Retry))
		b.WriteByte('\n')
	}
	// Always emit at least one data: line so heartbeats stay valid frames.
	if e.Data == "" {
		b.WriteString("data: \n")
	} else {
		// Normalize CRLF first so each SSE line ending produces one data field break.
		data := strings.ReplaceAll(e.Data, "\r\n", "\n")
		data = strings.ReplaceAll(data, "\r", "\n")
		for _, line := range strings.Split(data, "\n") {
			b.WriteString("data: ")
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')

	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("sse: write event: %w", err)
	}
	return nil
}
