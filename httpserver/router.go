// Package httpserver реализует общий HTTP-контракт ошибок, health и корреляции.
package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
	"github.com/0ne290/ArchLab.Go.Kernel/observability"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Response описывает готовый ответ. Заголовки и тело записываются общей границей.
type Response struct {
	Status int
	Header http.Header
	Body   any
}

// Endpoint возвращает ответ или ошибку. Запись ответа принадлежит Router.
type Endpoint func(*http.Request) (Response, error)

// Router регистрирует HTTP-точки входа и применяет общий конвейер.
type Router struct {
	mux       *http.ServeMux
	telemetry *observability.Telemetry
}

// NewRouter создаёт маршрутизатор с диагностикой переданного приложения.
func NewRouter(telemetry *observability.Telemetry) *Router {
	if telemetry == nil {
		panic("HTTP router requires telemetry")
	}
	return &Router{mux: http.NewServeMux(), telemetry: telemetry}
}

// Handle регистрирует шаблон net/http и стабильное имя операции.
func (r *Router) Handle(pattern, operation string, endpoint Endpoint) {
	if operation == "" || endpoint == nil {
		panic("HTTP route requires operation name and endpoint")
	}
	r.mux.Handle(pattern, r.wrap("http", operation, endpoint))
}

// ServeHTTP передаёт распознанный маршрут mux. Ошибки маршрутизации имеют общий формат.
func (r *Router) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	handler, pattern := r.mux.Handler(request)
	if pattern != "" {
		r.mux.ServeHTTP(writer, request)
		return
	}
	rejection := &routeRejection{header: make(http.Header)}
	handler.ServeHTTP(rejection, request)
	r.wrap("http", "UnmatchedRoute", func(*http.Request) (Response, error) {
		return Response{Status: rejection.status, Header: http.Header{"Allow": rejection.header.Values("Allow")}}, nil
	}).ServeHTTP(writer, request)
}

// routeRejection сохраняет код и Allow ответа, сформированного net/http.
type routeRejection struct {
	header http.Header
	status int
}

// Header возвращает временный набор заголовков.
func (r *routeRejection) Header() http.Header { return r.header }

// WriteHeader запоминает код отклонённого маршрута.
func (r *routeRejection) WriteHeader(status int) { r.status = status }

// Write отбрасывает стандартное текстовое тело ошибки маршрутизации.
func (r *routeRejection) Write(p []byte) (int, error) { return len(p), nil }

// wrap связывает контекст, обработчик, состояние клиента и безопасный ответ.
func (r *Router) wrap(category, operation string, endpoint Endpoint) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		ctx := observability.Propagator().Extract(request.Context(), propagation.HeaderCarrier(request.Header))
		ctx, finish := r.telemetry.Start(ctx, category, operation, trace.SpanKindServer)
		outcome, code := "unexpected", "HTTP_BOUNDARY_FAILED"
		defer func() { finish(outcome, code) }()

		response, err := call(endpoint, request.WithContext(ctx))
		outcome, code = apperror.Outcome(ctx, err)
		if ctx.Err() != nil && (err == nil || outcome == "cancelled") {
			outcome, code = "cancelled", ""
			return
		}
		if ctx.Err() != nil {
			return
		}
		traceID := observability.TraceID(ctx)
		if traceID != "" {
			writer.Header().Set("X-Correlation-ID", traceID)
		}
		if err != nil {
			response = toProblem(err, traceID)
		} else if response.Status >= 400 {
			code = "HTTP_" + strconv.Itoa(response.Status)
			content, ok := response.Body.(problem)
			if ok {
				code = content.Code
			} else {
				content = problem{Code: code, Message: http.StatusText(response.Status)}
			}
			outcome = "expected"
			if response.Status >= 500 {
				outcome, content.TraceID = "unexpected", traceID
			}
			response.Body = content
		}
		body, err := encode(response)
		if err != nil {
			outcome, code = "unexpected", "HTTP_RESPONSE_ENCODING_FAILED"
			response = toProblem(apperror.New(apperror.Internal, code, "Response encoding failed.", err), traceID)
			body, _ = encode(response)
		}
		if ctx.Err() != nil {
			if outcome != "unexpected" {
				outcome, code = "cancelled", ""
			}
			return
		}
		if err := write(writer, request.Method, response, body); err != nil && outcome != "unexpected" {
			if ctx.Err() != nil {
				outcome, code = "cancelled", ""
			} else {
				outcome, code = "unexpected", "HTTP_RESPONSE_WRITE_FAILED"
			}
		}
	}
}

// call переводит panic обработчика в безопасный отказ HTTP-границы.
func call(endpoint Endpoint, request *http.Request) (response Response, err error) {
	defer func() {
		if recover() != nil {
			response = Response{}
			err = apperror.New(apperror.Internal, "HTTP_HANDLER_PANIC", "Unexpected HTTP handler failure.", nil)
		}
	}()
	return endpoint(request)
}

// problem — машинно-читаемое тело отказа.
type problem struct {
	Code    string           `json:"code"`
	Message string           `json:"message"`
	Issues  []apperror.Issue `json:"issues,omitempty"`
	TraceID string           `json:"traceId,omitempty"`
}

// toProblem отображает прикладную семантику в HTTP.
func toProblem(err error, traceID string) Response {
	content := problem{Code: "INTERNAL_ERROR", Message: "An unexpected error occurred.", TraceID: traceID}
	status := http.StatusInternalServerError
	var failure *apperror.Error
	if errors.As(err, &failure) {
		content.Code = failure.Code()
		switch failure.Kind() {
		case apperror.Invalid:
			status = http.StatusBadRequest
		case apperror.NotFound:
			status = http.StatusNotFound
		case apperror.Conflict:
			status = http.StatusConflict
		case apperror.Deadline:
			status = http.StatusGatewayTimeout
			content.Message = "The operation deadline was exceeded."
		case apperror.OutcomeUnknown:
			content.Message = "The transaction outcome could not be confirmed."
		}
		if status < 500 {
			content.Message, content.Issues, content.TraceID = failure.Message(), failure.Issues(), ""
		}
	}
	return Response{Status: status, Body: content}
}

// encode проверяет ответ до записи заголовков.
func encode(response Response) (body []byte, err error) {
	defer func() {
		if recover() != nil {
			body, err = nil, errors.New("HTTP response encoder panicked")
		}
	}()
	if response.Status < 200 || response.Status > 599 {
		return nil, errors.New("invalid HTTP response status")
	}
	if response.Body == nil || response.Status == http.StatusNoContent || response.Status == http.StatusNotModified {
		return nil, nil
	}
	return json.Marshal(response.Body)
}

// write совершает единственную попытку отправки ответа.
func write(writer http.ResponseWriter, method string, response Response, body []byte) error {
	for key, values := range response.Header {
		for _, value := range values {
			writer.Header().Add(key, value)
		}
	}
	if len(body) != 0 {
		contentType := "application/json"
		if _, ok := response.Body.(problem); ok {
			contentType = "application/problem+json"
		}
		writer.Header().Set("Content-Type", contentType)
		writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
		writer.Header().Set("X-Content-Type-Options", "nosniff")
	}
	writer.WriteHeader(response.Status)
	if len(body) == 0 || method == http.MethodHead {
		return nil
	}
	_, err := writer.Write(body)
	return err
}
