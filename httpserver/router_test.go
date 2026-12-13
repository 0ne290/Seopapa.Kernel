package httpserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
	"github.com/0ne290/ArchLab.Go.Kernel/observability"
)

// testRouter собирает HTTP-границу для прямого вызова без HTTP-сервера.
func testRouter(t *testing.T, logs io.Writer) *Router {
	t.Helper()
	telemetry, err := observability.New(t.Context(), slog.New(slog.NewJSONHandler(logs, nil)),
		observability.Options{ServiceName: "test", Version: "test", Environment: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = telemetry.Shutdown(context.Background()) })
	return NewRouter(telemetry)
}

// TestRouter_UnexpectedFailure_DoesNotDiscloseCause проверяет код, формат и корреляцию.
func TestRouter_UnexpectedFailure_DoesNotDiscloseCause(t *testing.T) {
	var logs strings.Builder
	router := testRouter(t, &logs)
	router.Handle("GET /projects/{id}", "GetProject", func(*http.Request) (Response, error) {
		return Response{}, apperror.New(apperror.OutcomeUnknown, "TRANSACTION_OUTCOME_UNKNOWN", "unknown", errors.New("private-cause"))
	})
	request := httptest.NewRequest(http.MethodGet, "/projects/private-id?secret=private-query", nil)
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	request.Header.Set("traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError ||
		response.Header().Get("Content-Type") != "application/problem+json" ||
		response.Header().Get("X-Correlation-ID") != traceID {
		t.Fatalf("status = %d, headers = %v", response.Code, response.Header())
	}
	body := response.Body.String()
	if !strings.Contains(body, "TRANSACTION_OUTCOME_UNKNOWN") || !strings.Contains(body, traceID) {
		t.Fatalf("error body does not contain its code and trace: %s", body)
	}
	if strings.Contains(body+logs.String(), "private-") {
		t.Fatal("body or log contains private data")
	}
}

// TestRouter_MethodMismatch_PreservesAllow проверяет унифицированный ответ для 405.
func TestRouter_MethodMismatch_PreservesAllow(t *testing.T) {
	router := testRouter(t, io.Discard)
	router.Handle("POST /projects", "PostProject", func(*http.Request) (Response, error) {
		t.Fatal("wrong method reached endpoint")
		return Response{}, nil
	})
	request := httptest.NewRequest(http.MethodGet, "/projects", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "POST" ||
		!strings.Contains(response.Body.String(), "HTTP_405") {
		t.Fatalf("status = %d, response = %q, headers = %v", response.Code, response.Body, response.Header())
	}
}

// TestRouter_RequestCancelled_WritesNothing проверяет отказ от записи ушедшему клиенту.
func TestRouter_RequestCancelled_WritesNothing(t *testing.T) {
	router := testRouter(t, io.Discard)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	router.Handle("GET /projects", "GetProjects", func(request *http.Request) (Response, error) {
		cancel()
		return Response{}, request.Context().Err()
	})
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/projects", nil)
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	if response.Body.Len() != 0 || len(response.Header()) != 0 {
		t.Fatalf("unexpected response after cancellation: %s", response.Body)
	}
}

// TestHealth_ProbeFailure_KeepsLivenessIndependent проверяет пробы с подменой зависимости.
func TestHealth_ProbeFailure_KeepsLivenessIndependent(t *testing.T) {
	router := testRouter(t, io.Discard)
	checks := 0
	health := NewHealth(time.Second, func(context.Context) error {
		checks++
		return errors.New("private database error")
	})
	health.Register(router)
	health.SetAccepting(true)
	live, ready := httptest.NewRecorder(), httptest.NewRecorder()

	router.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	router.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/health/ready", nil))

	if live.Code != http.StatusOK || ready.Code != http.StatusServiceUnavailable || checks != 1 {
		t.Fatalf("liveness = %d, readiness = %d, checks = %d", live.Code, ready.Code, checks)
	}
	if !strings.Contains(ready.Body.String(), "READINESS_NOT_READY") ||
		strings.Contains(ready.Body.String(), "private database error") {
		t.Fatalf("unexpected readiness body: %s", ready.Body)
	}
}
