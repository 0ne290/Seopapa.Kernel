// Package observability связывает безопасную диагностику операций с контекстом трассировки.
package observability

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Options описывает ресурс и при необходимости базовый адрес OTLP/HTTP.
type Options struct {
	ServiceName string
	Version     string
	Environment string
	Endpoint    string
}

// Telemetry владеет providers. События журналов передаются в переданный logger.
type Telemetry struct {
	logger   *slog.Logger
	traces   *sdktrace.TracerProvider
	metrics  *sdkmetric.MeterProvider
	tracer   trace.Tracer
	count    metric.Int64Counter
	duration metric.Float64Histogram
}

// New создаёт providers с явным ресурсом и включает экспорт при заданном адресе.
func New(ctx context.Context, logger *slog.Logger, options Options) (*Telemetry, error) {
	if logger == nil || options.ServiceName == "" || options.Version == "" || options.Environment == "" {
		return nil, errors.New("telemetry requires logger, service name, version and environment")
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", options.ServiceName),
		attribute.String("service.version", options.Version),
		attribute.String("deployment.environment.name", options.Environment),
	)
	traceOptions := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
	}
	metricOptions := []sdkmetric.Option{sdkmetric.WithResource(res)}
	if options.Endpoint != "" {
		endpoint, err := url.Parse(options.Endpoint)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
			endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
			(endpoint.Scheme != "https" && endpoint.Scheme != "http") {
			return nil, errors.New("OTLP endpoint must be an absolute HTTP(S) URL without credentials, query or fragment")
		}
		traceExporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(endpoint.JoinPath("v1/traces").String()))
		if err != nil {
			return nil, errors.New("could not initialize OTLP trace exporter")
		}
		metricExporter, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(endpoint.JoinPath("v1/metrics").String()))
		if err != nil {
			_ = traceExporter.Shutdown(ctx)
			return nil, errors.New("could not initialize OTLP metric exporter")
		}
		traceOptions = append(traceOptions, sdktrace.WithBatcher(traceExporter))
		metricOptions = append(metricOptions, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)))
	}

	traces := sdktrace.NewTracerProvider(traceOptions...)
	metrics := sdkmetric.NewMeterProvider(metricOptions...)
	meter := metrics.Meter("engineering.kernel")
	count, countErr := meter.Int64Counter("engineering.operation.completed")
	duration, durationErr := meter.Float64Histogram("engineering.operation.duration", metric.WithUnit("s"))
	telemetry := &Telemetry{logger: logger, traces: traces, metrics: metrics,
		tracer: traces.Tracer("engineering.kernel"), count: count, duration: duration}
	if countErr != nil || durationErr != nil {
		return nil, errors.Join(countErr, durationErr, telemetry.Shutdown(ctx))
	}
	return telemetry, nil
}

// Propagator переносит только W3C Trace Context.
func Propagator() propagation.TextMapPropagator { return propagation.TraceContext{} }

// ObserveOperation открывает внутренний span прикладного конвейера.
func (t *Telemetry) ObserveOperation(ctx context.Context, name string) (context.Context, func(outcome, code string)) {
	return t.Start(ctx, "application", name, trace.SpanKindInternal)
}

// Start измеряет именованную операцию. Имена, исходы и коды должны быть ограниченными.
func (t *Telemetry) Start(ctx context.Context, category, name string, kind trace.SpanKind) (context.Context, func(outcome, code string)) {
	started := time.Now()
	ctx, span := t.tracer.Start(ctx, name, trace.WithSpanKind(kind), trace.WithAttributes(
		attribute.String("operation.category", category),
	))
	return ctx, func(outcome, code string) {
		defer span.End()
		elapsed := time.Since(started).Seconds()
		attrs := metric.WithAttributes(
			attribute.String("operation.category", category),
			attribute.String("operation.name", name),
			attribute.String("operation.outcome", outcome),
		)
		t.count.Add(ctx, 1, attrs)
		t.duration.Record(ctx, elapsed, attrs)
		span.SetAttributes(attribute.String("operation.outcome", outcome))
		if category == "health" && outcome == "success" {
			return
		}
		level := slog.LevelInfo
		switch outcome {
		case "expected":
			level = slog.LevelWarn
		case "unexpected":
			level = slog.LevelError
			span.SetStatus(codes.Error, code)
		}
		t.logger.Log(ctx, level, "Operation completed",
			"category", category, "operation", name, "outcome", outcome, "code", code,
			"duration_seconds", elapsed, "trace_id", span.SpanContext().TraceID().String(),
			"span_id", span.SpanContext().SpanID().String(),
		)
	}
}

// TraceID возвращает идентификатор текущей трассы при наличии валидного контекста.
func TraceID(ctx context.Context) string {
	span := trace.SpanContextFromContext(ctx)
	if !span.IsValid() {
		return ""
	}
	return span.TraceID().String()
}

// Shutdown освобождает providers в рамках переданного бюджета.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	return errors.Join(t.metrics.Shutdown(ctx), t.traces.Shutdown(ctx))
}
