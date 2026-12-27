package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/internal/telemetry"
)

const (
	httpStatusClientClosedRequest = 499
	slowReadThresholdMS           = 1000
	headerXTraceID                = "X-Trace-Id"
)

func isClientCanceled(ctx context.Context, err error) bool {
	return ctx != nil && errors.Is(ctx.Err(), context.Canceled) && (err == nil || errors.Is(err, context.Canceled))
}

func (s *Server) telemetryWideEventMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	httpLogger := s.logger.With(slog.String("component", "http"))
	return func(c *echo.Context) error {
		started := time.Now()
		req := c.Request()

		reqID := strings.TrimSpace(c.Response().Header().Get(echo.HeaderXRequestID))
		if reqID == "" {
			reqID = strings.TrimSpace(req.Header.Get(echo.HeaderXRequestID))
		}

		traceID := parseIncomingTraceID(req)
		if traceID == "" {
			traceID = telemetry.NewTraceID()
		}
		spanID := telemetry.NewSpanID()

		c.Response().Header().Set(headerXTraceID, traceID)

		reqCtx := telemetry.WithTraceInfo(req.Context(), telemetry.TraceInfo{
			TraceID:   traceID,
			SpanID:    spanID,
			RequestID: reqID,
		})
		reqCtx, wideEv := telemetry.WithRequestWideEvent(reqCtx)
		c.SetRequest(req.WithContext(reqCtx))

		err := next(c)
		durMS := max(0, time.Since(started).Milliseconds())
		finalCtx := c.Request().Context()

		extraAttrs, markedCanceled, errOp, recordedErr := wideEv.Snapshot()
		_, status := echo.ResolveResponseStatus(c.Response(), err)

		if markedCanceled || (err != nil && isClientCanceled(finalCtx, err)) {
			status = httpStatusClientClosedRequest
			err = nil
		}

		route := strings.TrimSpace(c.Path())
		urlPath := req.URL.Path
		if route == "" {
			route = urlPath
		}

		lvl := classifyHTTPWideEventLevel(req.Method, urlPath, status, durMS)
		if !httpLogger.Enabled(finalCtx, lvl) {
			return err
		}

		attrs := make([]slog.Attr, 0, 8+len(extraAttrs))
		attrs = append(attrs,
			slog.String("http.request.method", req.Method),
			slog.String("http.route", route),
			slog.String("url.path", urlPath),
			slog.Int("http.response.status_code", status),
			slog.Int64("duration_ms", durMS),
		)
		if ip := strings.TrimSpace(c.RealIP()); ip != "" {
			attrs = append(attrs, slog.String("client.address", ip))
		}
		attrs = append(attrs, extraAttrs...)

		if status == httpStatusClientClosedRequest {
			attrs = append(attrs, slog.String("error.type", "client_canceled"))
		} else {
			activeErr := recordedErr
			if activeErr == nil && err != nil {
				activeErr = err
			}
			if errOp != "" {
				attrs = append(attrs, slog.String("error.operation", errOp))
			}
			if activeErr != nil {
				attrs = append(attrs,
					slog.String("error.type", fmt.Sprintf("%T", activeErr)),
					slog.String("error.message", activeErr.Error()),
				)
			}
		}

		httpLogger.LogAttrs(finalCtx, lvl, "http.request", attrs...)
		return err
	}
}

func parseIncomingTraceID(req *http.Request) string {
	if req == nil {
		return ""
	}
	if tp := strings.TrimSpace(req.Header.Get("Traceparent")); tp != "" {
		parts := strings.Split(tp, "-")
		if len(parts) == 4 && len(parts[1]) == 32 {
			return parts[1]
		}
	}
	return ""
}

func classifyHTTPWideEventLevel(method, urlPath string, status int, durMS int64) slog.Level {
	if status >= 500 {
		return slog.LevelError
	}
	if status == httpStatusClientClosedRequest {
		return slog.LevelDebug
	}
	if status >= 400 {
		return slog.LevelWarn
	}
	if urlPath == "/livez" || urlPath == "/readyz" || urlPath == "/v1/health" {
		return slog.LevelDebug
	}
	if method == http.MethodGet && durMS < slowReadThresholdMS {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
