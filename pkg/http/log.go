package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"regexp"
	"slices"
	"strings"

	"go.mws.cloud/util-toolset/pkg/utils/zaputil"
	"go.uber.org/zap"

	"go.mws.cloud/go-sdk/pkg/clock"
)

const (
	tokenPrefixLength = 8
	mask              = "*******"
)

var accessTokenRegexp = regexp.MustCompile(`"(accessToken|access_token)"\s*:\s*"([^"]+)"`)

// Log is an HTTP client middleware that logs HTTP requests and responses. It
// also logs any errors and panics that occur during requests.
func Log(log *zap.Logger, opts ...LogOption) Middleware {
	o := newLogOpts(opts...)
	return func(rt http.RoundTripper) http.RoundTripper {
		return RoundTripperFunc(func(req *http.Request) (resp *http.Response, err error) {
			log := log
			start := o.clock.Now()
			fields := []zap.Field{
				zap.String("http_req_host", req.Host),
				zap.String("http_req_method", req.Method),
				zap.String("http_req_url", req.URL.Redacted()),
			}
			fields = append(fields, requestFields(req)...)
			if o.trace {
				// use clean context to avoid [httptrace.ClientTrace] hooks on
				// the fake round trip in [httputil.DumpRequestOut]
				reqToDump := req.Clone(context.Background())
				reqToDump.Body, req.Body, err = drainBody(req.Body)
				if err != nil {
					log.Error("drain request body before dump", zap.Error(err))
					return nil, fmt.Errorf("drain body: %w", err)
				}
				if reqDump, dumpErr := httputil.DumpRequestOut(reqToDump, true); dumpErr == nil {
					fields = append(fields, zap.ByteString("http_req_dump", redactReqDump(req, reqDump)))
				} else {
					fields = append(fields, zap.NamedError("dump_req_err", dumpErr))
				}
			}

			defer func() {
				fields = append(fields, zap.Duration("http_req_duration", o.clock.Since(start)))
				log = log.With(fields...)

				if r := recover(); r != nil {
					log.Error("panic occurred during request",
						o.stack("stacktrace"),
						zap.Any("reason", r))
					panic(r)
				}
				if err != nil {
					log.Error("request failed", zap.Error(err))
					return
				}

				if o.trace {
					if respDump, dumpErr := httputil.DumpResponse(resp, true); dumpErr == nil {
						log = log.With(zap.ByteString("http_resp_dump", redactRespDump(respDump)))
					} else {
						log = log.With(zap.NamedError("dump_resp_err", dumpErr))
					}
				}

				log = log.With(
					zap.Int("http_resp_code", resp.StatusCode),
					zap.String("http_resp_proto", resp.Proto),
					zap.String("http_resp_status", resp.Status),
					zap.Int64("http_resp_size", resp.ContentLength))

				switch {
				case resp.StatusCode >= http.StatusInternalServerError:
					log.Error("request completed with server error")
				case resp.StatusCode >= http.StatusBadRequest && resp.StatusCode != http.StatusNotFound:
					log.Warn("request completed with client error")
				default:
					log.Info("request completed")
				}
			}()
			return rt.RoundTrip(req)
		})
	}
}

// drainBody reads all of b to memory and then returns two equivalent
// ReadClosers yielding the same bytes.
//
// It returns an error if the initial slurp of all bytes fails. It does not attempt
// to make the returned ReadClosers have identical error-matching behavior.
//
// Cloned from "net/http/httputil".
func drainBody(b io.ReadCloser) (r1, r2 io.ReadCloser, err error) {
	if b == nil || b == http.NoBody {
		// No copying needed. Preserve the magic sentinel meaning of NoBody.
		return http.NoBody, http.NoBody, nil
	}
	var buf bytes.Buffer
	if _, err = buf.ReadFrom(b); err != nil {
		return nil, b, err
	}
	if err = b.Close(); err != nil {
		return nil, b, err
	}
	return io.NopCloser(&buf), io.NopCloser(bytes.NewReader(buf.Bytes())), nil
}

func redactReqDump(req *http.Request, dump []byte) []byte {
	dump = redactDump(dump)
	prefix, token, ok := strings.Cut(req.Header.Get("Authorization"), " ")
	if !ok {
		token = prefix
	}
	if token == "" {
		return dump
	}
	return bytes.ReplaceAll(dump, []byte(token), redact([]byte(token)))
}

func redactRespDump(dump []byte) []byte {
	return redactDump(dump)
}

func redactDump(dump []byte) []byte {
	return accessTokenRegexp.ReplaceAllFunc(dump, func(match []byte) []byte {
		_, token, _ := bytes.Cut(match, []byte(":"))
		token = bytes.TrimSpace(token)
		token = token[1 : len(token)-1] // trim quotes
		if len(token) == 0 {
			return match
		}
		return bytes.ReplaceAll(dump, token, redact(token))
	})
}

func redact(token []byte) []byte {
	if len(token) <= tokenPrefixLength {
		return []byte(mask)
	}
	redacted := slices.Clone(token[:tokenPrefixLength])
	return append(redacted, mask...)
}

// LogOption is a functional option for the log middleware configuration.
type LogOption func(*logOpts)

// WithLogTrace enables request and response tracing for the log middleware.
func WithLogTrace() LogOption {
	return func(o *logOpts) {
		o.trace = true
	}
}

// WithLogClock sets the clock for the log middleware.
func WithLogClock(clock clock.Clock) LogOption {
	return func(o *logOpts) {
		o.clock = clock
	}
}

func withLogStack(stack func(string) zap.Field) LogOption {
	return func(o *logOpts) {
		o.stack = stack
	}
}

type logOpts struct {
	trace bool
	clock clock.Clock
	stack func(string) zap.Field
}

func newLogOpts(opts ...LogOption) logOpts {
	o := logOpts{
		clock: clock.NewReal(),
		stack: func(key string) zap.Field {
			return zap.StackSkip(key, 1)
		},
	}

	for _, opt := range opts {
		opt(&o)
	}

	return o
}

func requestFields(req *http.Request) []zap.Field {
	fields := make([]zap.Field, 0, 4) //nolint:mnd // maximum number of fields to append

	fields = append(fields, zaputil.Ctx(req.Context()))
	if requestID := req.Header.Get(HeaderRequestIDKey); requestID != "" {
		fields = append(fields, zap.String("request_id", requestID))
	}
	if token := req.Header.Get(HeaderIdempotencyKey); token != "" {
		fields = append(fields, zap.String("http_req_idempt", token))
	}

	return fields
}
