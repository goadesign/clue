package log

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	goa "goa.design/goa/v3/pkg"
)

func TestHTTP(t *testing.T) {
	now := timeNow
	timeNow = func() time.Time { return time.Date(2022, time.January, 9, 20, 29, 45, 0, time.UTC) }
	defer func() { timeNow = now }()
	timeSince = func(_ time.Time) time.Duration { return 42 * time.Millisecond }
	defer func() { timeSince = time.Since }()
	shortID = func() string { return "test-request-id" }
	defer func() { shortID = randShortID }()

	prefix := `{"time":"2022-01-09T20:29:45Z","level":"info","request_id":"test-request-id","msg":"start","http.method":"GET","http.url":"http://example.com","http.remote_addr":""}`
	entry := `{"time":"2022-01-09T20:29:45Z","level":"info","request_id":"test-request-id","key1":"value1","key2":"value2"}`
	suffix := `{"time":"2022-01-09T20:29:45Z","level":"info","request_id":"test-request-id","msg":"end","http.method":"GET","http.url":"http://example.com","http.status":0,"http.time_ms":42,"http.bytes":0}`

	cases := []struct {
		name     string
		opt      HTTPLogOption
		expected string
	}{
		{
			name:     "default",
			expected: prefix + "\n" + entry + "\n" + suffix + "\n",
		},
		{
			name: "with path filter",
			opt:  WithPathFilter(regexp.MustCompile("")),
		},
		{
			name:     "with disable request logging",
			opt:      WithDisableRequestLogging(),
			expected: entry + "\n",
		},
		{
			name:     "with disable request ID",
			opt:      WithDisableRequestID(),
			expected: strings.ReplaceAll(prefix+"\n"+entry+"\n"+suffix+"\n", `"request_id":"test-request-id",`, ""),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var handler http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
				Print(req.Context(), KV{"key1", "value1"}, KV{"key2", "value2"})
			})
			var buf bytes.Buffer
			ctx := Context(context.Background(), WithOutputs(Output{Writer: &buf, Format: FormatJSON}))

			handler = HTTP(ctx, c.opt)(handler)

			req, _ := http.NewRequest("GET", "http://example.com", nil)

			handler.ServeHTTP(nil, req)

			assert.Equal(t, c.expected, buf.String())
		})
	}
}

func TestEndpoint(t *testing.T) {
	now := timeNow
	timeNow = func() time.Time { return time.Date(2022, time.January, 9, 20, 29, 45, 0, time.UTC) }
	defer func() { timeNow = now }()
	endpoint := func(ctx context.Context, _ any) (any, error) {
		Printf(ctx, "test")
		return nil, nil
	}
	cases := []struct {
		name     string
		sname    string
		mname    string
		expected string
	}{
		{"service and method name", "Service", "Method", `{"time":"2022-01-09T20:29:45Z","level":"info","goa.service":"Service","goa.method":"Method","msg":"test"}`},
		{"no service name", "", "Method", `{"time":"2022-01-09T20:29:45Z","level":"info","goa.method":"Method","msg":"test"}`},
		{"no method name", "Service", "", `{"time":"2022-01-09T20:29:45Z","level":"info","goa.service":"Service","msg":"test"}`},
		{"no service or method name", "", "", `{"time":"2022-01-09T20:29:45Z","level":"info","msg":"test"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			ctx := Context(context.Background(), WithOutputs(Output{Writer: &buf, Format: FormatJSON}))
			if c.sname != "" {
				ctx = context.WithValue(ctx, goa.ServiceKey, c.sname)
			}
			if c.mname != "" {
				ctx = context.WithValue(ctx, goa.MethodKey, c.mname)
			}

			_, err := Endpoint(endpoint)(ctx, nil)
			assert.NoError(t, err)

			assert.Equal(t, c.expected+"\n", buf.String())
		})
	}
}

func TestClient(t *testing.T) {
	successLogs := `time=2022-01-09T20:29:45Z level=info msg="finished client HTTP request" http.method=GET http.url=$URL http.status="200 OK" http.time_ms=42`
	errorLogs := `time=2022-01-09T20:29:45Z level=error err=error msg="finished client HTTP request" http.method=GET http.url=$URL`
	statusLogs := `time=2022-01-09T20:29:45Z level=error err="200 OK" msg="finished client HTTP request" http.method=GET http.url=$URL http.status="200 OK" http.time_ms=42`
	cases := []struct {
		name      string
		noLog     bool
		clientErr error
		opt       HTTPClientLogOption
		expected  string
	}{
		{"no logger", true, nil, nil, ""},
		{"success", false, nil, nil, successLogs},
		{"error", false, fmt.Errorf("error"), nil, errorLogs},
		{"error with status", false, nil, WithErrorStatus(200), statusLogs},
	}
	now := timeNow
	timeNow = func() time.Time { return time.Date(2022, time.January, 9, 20, 29, 45, 0, time.UTC) }
	defer func() { timeNow = now }()
	duration := 42 * time.Millisecond
	since := timeSince
	timeSince = func(_ time.Time) time.Duration { return duration }
	defer func() { timeSince = since }()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			ctx := Context(context.Background(), WithOutputs(Output{Writer: &buf, Format: FormatText}))
			if c.noLog {
				ctx = context.Background()
			}
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.Write([]byte(`OK`)) })) //nolint:errcheck
			defer server.Close()
			client := server.Client()
			if c.clientErr != nil {
				client.Transport = &errorClient{err: c.clientErr}
			}
			if c.opt != nil {
				client.Transport = Client(client.Transport, c.opt)
			} else {
				client.Transport = Client(client.Transport)
			}

			req, _ := http.NewRequest("GET", server.URL, nil)
			req = req.WithContext(ctx)

			client.Do(req) // nolint:errcheck

			expected := strings.ReplaceAll(c.expected, "$URL", server.URL)
			assert.Equal(t, strings.TrimSpace(buf.String()), expected)
		})
	}
}

func TestWithPathFilter(t *testing.T) {
	var handler http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		Print(req.Context(), KV{"key1", "value1"}, KV{"key2", "value2"})
	})
	var buf bytes.Buffer
	ctx := Context(context.Background(), WithOutputs(Output{Writer: &buf, Format: FormatJSON}))

	handler = HTTP(ctx, WithPathFilter(regexp.MustCompile("/path/to/ignore")))(handler)

	req, _ := http.NewRequest("GET", "http://example.com/path/to/ignore", nil)

	handler.ServeHTTP(nil, req)

	assert.Empty(t, buf.String())
}

func TestWithRequestLogFunc(t *testing.T) {
	now := timeNow
	timeNow = func() time.Time { return time.Date(2022, time.January, 9, 20, 29, 45, 0, time.UTC) }
	defer func() { timeNow = now }()
	timeSince = func(_ time.Time) time.Duration { return 42 * time.Millisecond }
	defer func() { timeSince = time.Since }()
	shortID = func() string { return "test-request-id" }
	defer func() { shortID = randShortID }()

	var loggedKeyvals []Fielder
	customLogFunc := func(ctx context.Context, keyvals ...Fielder) {
		loggedKeyvals = append(loggedKeyvals, keyvals...)
	}

	var handler http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
	})
	var buf bytes.Buffer
	ctx := Context(context.Background(), WithOutputs(Output{Writer: &buf, Format: FormatJSON}))

	handler = HTTP(ctx, WithRequestLogFunc(customLogFunc))(handler)

	req, _ := http.NewRequest("GET", "http://example.com", nil)
	handler.ServeHTTP(nil, req)

	// Verify matching start/end
	assert.Contains(t, loggedKeyvals, KV{K: MessageKey, V: "start"})
	assert.Contains(t, loggedKeyvals, KV{K: MessageKey, V: "end"})

	// Verify that nothing was written to the buffer since we're using custom log func
	assert.Empty(t, buf.String())
}

func TestHTTPResponseController(t *testing.T) {
	flushErrSentinel := errors.New("flush failed")
	deadline := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

	t.Run("flush through unwrap wrapper", func(t *testing.T) {
		rec := httptest.NewRecorder()
		outer := &unwrapOnlyResponseWriter{ResponseWriter: rec}
		var flushErr error
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte("data: hello\n\n"))
			require.NoError(t, err)
			flushErr = http.NewResponseController(w).Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(outer, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.NoError(t, flushErr)
		assert.True(t, rec.Flushed)
		assert.Equal(t, "data: hello\n\n", rec.Body.String())
		assert.Contains(t, logs.String(), `"http.status":200`)
		assert.Contains(t, logs.String(), `"http.bytes":13`)
	})

	t.Run("flush propagates FlushError", func(t *testing.T) {
		inner := &flushErrorResponseWriter{
			plainResponseWriter: newPlainResponseWriter(),
			err:                 flushErrSentinel,
		}
		var flushErr error
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flushErr = http.NewResponseController(w).Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(inner, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.ErrorIs(t, flushErr, flushErrSentinel)
	})

	t.Run("flush unsupported", func(t *testing.T) {
		inner := newPlainResponseWriter()
		var flushErr error
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flushErr = http.NewResponseController(w).Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(inner, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.ErrorIs(t, flushErr, http.ErrNotSupported)
	})

	t.Run("direct Flusher through unwrap wrapper", func(t *testing.T) {
		rec := httptest.NewRecorder()
		outer := &unwrapOnlyResponseWriter{ResponseWriter: rec}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flusher, ok := w.(http.Flusher)
			require.True(t, ok)
			flusher.Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(outer, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.True(t, rec.Flushed)
	})

	t.Run("direct Flusher calls FlushError-only writer", func(t *testing.T) {
		inner := &flushErrorResponseWriter{plainResponseWriter: newPlainResponseWriter()}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flusher, ok := w.(http.Flusher)
			require.True(t, ok)
			flusher.Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(inner, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.Equal(t, 1, inner.flushed)
	})

	t.Run("direct Flusher respects intermediate FlushError wrapper over Flusher", func(t *testing.T) {
		rec := httptest.NewRecorder()
		outer := &flushErrorUnwrapResponseWriter{ResponseWriter: rec}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			flusher, ok := w.(http.Flusher)
			require.True(t, ok)
			flusher.Flush()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(outer, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.Equal(t, 1, outer.flushed)
		assert.False(t, rec.Flushed)
	})

	t.Run("write deadline via Unwrap", func(t *testing.T) {
		inner := &deadlineResponseWriter{plainResponseWriter: newPlainResponseWriter()}
		var deadlineErr error
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			deadlineErr = http.NewResponseController(w).SetWriteDeadline(deadline)
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(inner, httptest.NewRequest(http.MethodGet, "/events", nil))

		assert.NoError(t, deadlineErr)
		assert.Equal(t, deadline, inner.writeDeadline)
	})

	t.Run("hijack through unwrap wrapper", func(t *testing.T) {
		inner := &hijackResponseWriter{plainResponseWriter: newPlainResponseWriter()}
		outer := &unwrapOnlyResponseWriter{ResponseWriter: inner}
		var (
			directErr error
			ctrlErr   error
		)
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hijacker, ok := w.(http.Hijacker)
			require.True(t, ok)
			_, _, directErr = hijacker.Hijack()
			_, _, ctrlErr = http.NewResponseController(w).Hijack()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(outer, httptest.NewRequest(http.MethodGet, "/ws", nil))

		assert.NoError(t, directErr)
		assert.NoError(t, ctrlErr)
		assert.Equal(t, 2, inner.hijacked)
	})

	t.Run("hijack unsupported", func(t *testing.T) {
		inner := newPlainResponseWriter()
		var hijackErr error
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _, hijackErr = http.NewResponseController(w).Hijack()
		})
		var logs bytes.Buffer
		ctx := Context(context.Background(), WithOutputs(Output{Writer: &logs, Format: FormatJSON}))

		HTTP(ctx)(handler).ServeHTTP(inner, httptest.NewRequest(http.MethodGet, "/ws", nil))

		assert.ErrorIs(t, hijackErr, http.ErrNotSupported)
	})
}

type (
	errorClient struct {
		err error
	}

	// plainResponseWriter implements only http.ResponseWriter without optional
	// flushing, hijacking, or deadline interfaces.
	plainResponseWriter struct {
		header http.Header
		status int
		body   bytes.Buffer
	}

	// unwrapOnlyResponseWriter simulates middleware that exposes optional
	// response writer interfaces solely through Unwrap.
	unwrapOnlyResponseWriter struct {
		http.ResponseWriter
	}

	// flushErrorResponseWriter implements FlushError to verify dispatch and error propagation.
	flushErrorResponseWriter struct {
		*plainResponseWriter
		flushed int
		err     error
	}

	// flushErrorUnwrapResponseWriter simulates a buffering middleware that
	// implements Go 1.20+ FlushError and Unwrap without legacy http.Flusher.
	flushErrorUnwrapResponseWriter struct {
		http.ResponseWriter
		flushed int
	}

	// deadlineResponseWriter records SetWriteDeadline calls made via ResponseController.
	deadlineResponseWriter struct {
		*plainResponseWriter
		writeDeadline time.Time
	}

	// hijackResponseWriter counts Hijack calls without opening a real socket.
	hijackResponseWriter struct {
		*plainResponseWriter
		hijacked int
	}
)

func (c *errorClient) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, c.err
}

func newPlainResponseWriter() *plainResponseWriter {
	return &plainResponseWriter{header: make(http.Header)}
}

func (w *plainResponseWriter) Header() http.Header {
	return w.header
}

func (w *plainResponseWriter) Write(b []byte) (int, error) {
	return w.body.Write(b)
}

func (w *plainResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *unwrapOnlyResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *flushErrorResponseWriter) FlushError() error {
	w.flushed++
	return w.err
}

func (w *flushErrorUnwrapResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *flushErrorUnwrapResponseWriter) FlushError() error {
	w.flushed++
	return nil
}

func (w *deadlineResponseWriter) SetWriteDeadline(d time.Time) error {
	w.writeDeadline = d
	return nil
}

func (w *hijackResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked++
	return nil, nil, nil
}
