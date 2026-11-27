package http

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mws.cloud/util-toolset/pkg/testing/golden"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"go.mws.cloud/go-sdk/pkg/clock/fakeclock"
)

func TestLog(t *testing.T) {
	const token = "abracadabra"

	dir := golden.NewDir(t, golden.WithPath("testdata/log/golden"),
		golden.WithRecreateOnUpdate())

	for _, tt := range []struct {
		name             string
		configureRequest func(*testing.T, *http.Request) *http.Request
		opts             []LogOption
		authorization    string
		rt               http.RoundTripper
		wantErr          bool
	}{
		{name: "ok", rt: &mockRoundTripper{}},
		{
			name: "trace_no_auth",
			opts: []LogOption{WithLogTrace()},
			rt:   &mockRoundTripper{},
		},
		{
			name:          "trace_token",
			authorization: token,
			opts:          []LogOption{WithLogTrace()},
			rt:            &mockRoundTripper{},
		},
		{
			name:          "trace_basic_auth",
			authorization: "Basic " + token,
			opts:          []LogOption{WithLogTrace()},
			rt:            &mockRoundTripper{},
		},
		{
			name:          "trace_bearer_token",
			authorization: "Bearer " + token,
			opts:          []LogOption{WithLogTrace()},
			rt:            &mockRoundTripper{},
		},
		{
			name: "trace_body",
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusOK, []byte(`{}`)), nil
			}},
		},
		{
			name: "trace_body_with_access_token",
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusOK, []byte(`{"accessToken": "`+token+`"}`)), nil
			}},
		},
		{
			name: "trace_body_with_access_token_vm_metadata",
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusOK, []byte(`{"access_token": "`+token+`"}`)), nil
			}},
		},
		{
			name: "trace_body_with_httptrace",
			configureRequest: func(t *testing.T, r *http.Request) *http.Request {
				r.Body = io.NopCloser(bytes.NewReader([]byte("{}")))
				r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
					GotConn: func(info httptrace.GotConnInfo) {
						// check that hook is not called on the fake dump
						// request round trip with nil addresses
						require.NotNil(t, info.Conn.RemoteAddr())
						require.NotNil(t, info.Conn.LocalAddr())
					},
				}))
				return r
			},
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				body, _ := io.ReadAll(req.Body)
				return fakeResponse(req, http.StatusOK, body), nil
			}},
		},
		{
			name: "trace_request_body_with_access_token",
			configureRequest: func(t *testing.T, r *http.Request) *http.Request {
				r.Body = io.NopCloser(bytes.NewReader([]byte(`{"accessToken": "` + token + `"}`)))
				return r
			},
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				body, _ := io.ReadAll(req.Body)
				return fakeResponse(req, http.StatusOK, body), nil
			}},
		},
		{
			name: "trace_request_body_with_access_token_vm_metadata",
			configureRequest: func(t *testing.T, r *http.Request) *http.Request {
				r.Body = io.NopCloser(bytes.NewReader([]byte(`{"access_token": "` + token + `"}`)))
				return r
			},
			opts: []LogOption{WithLogTrace()},
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				body, _ := io.ReadAll(req.Body)
				return fakeResponse(req, http.StatusOK, body), nil
			}},
		},
		{
			name: "notFound",
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusNotFound, nil), nil
			}},
		},
		{
			name: "clientError",
			rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusBadRequest, nil), nil
			}},
		},
		{
			name: "serverError", rt: &mockRoundTripper{fn: func(req *http.Request, _ int) (*http.Response, error) {
				return fakeResponse(req, http.StatusInternalServerError, nil), nil
			}},
		},
		{
			name: "error",
			rt: &mockRoundTripper{fn: func(*http.Request, int) (*http.Response, error) {
				return nil, io.EOF
			}},
			wantErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			actual, logger := newTestLogger()
			clock := fakeclock.NewFake(fakeclock.WithAdvancingNowBy(128 * time.Millisecond))
			opts := []LogOption{WithLogClock(clock)}
			opts = append(opts, tt.opts...)
			l := Log(logger, opts...)(tt.rt)

			req := httptest.NewRequest(http.MethodGet, "http://example.com/"+tt.name, nil)
			req.Header.Set(HeaderRequestIDKey, "request-id")
			req.Header.Set(HeaderIdempotencyKey, "idempotency-key")
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			if tt.configureRequest != nil {
				req = tt.configureRequest(t, req)
			}

			_, err := l.RoundTrip(req) //nolint:bodyclose // response has no body
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			dir.String(t, tt.name+".jsonl", actual.String())
		})
	}
}

func TestLog_panic(t *testing.T) {
	dir := golden.NewDir(t, golden.WithPath("testdata/log/panic/golden"),
		golden.WithRecreateOnUpdate())

	actual, logger := newTestLogger()
	stack := func(s string) zap.Field { return zap.String(s, "stub") }
	rt := &mockRoundTripper{fn: func(*http.Request, int) (*http.Response, error) {
		panic("oops!")
	}}
	clock := fakeclock.NewFake(fakeclock.WithAdvancingNowBy(5 * time.Second))
	l := Log(logger, WithLogClock(clock), withLogStack(stack))(rt)

	req := httptest.NewRequest(http.MethodGet, "http://example.com/panic", nil)

	require.PanicsWithValue(t, "oops!", func() {
		l.RoundTrip(req) //nolint:bodyclose // response has no body
	})

	dir.String(t, "expected.jsonl", actual.String())
}

func newTestLogger() (out *strings.Builder, logger *zap.Logger) {
	buf := &strings.Builder{}
	enc := zapcore.NewJSONEncoder(zapcore.EncoderConfig{
		TimeKey:        zapcore.OmitKey,
		LevelKey:       "level",
		NameKey:        "component",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "message",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalLevelEncoder,
		EncodeTime:     zapcore.EpochTimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	})
	core := zapcore.NewCore(enc, zapcore.AddSync(buf), zapcore.DebugLevel)
	return buf, zap.New(core)
}
