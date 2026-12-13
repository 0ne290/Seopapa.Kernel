package httpserver

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"
)

// Check проверяет подключённую зависимость в пределах контекста пробы.
type Check func(context.Context) error

// Health связывает готовность процесса с пробами зависимостей.
type Health struct {
	accepting atomic.Bool
	budget    time.Duration
	checks    []Check
}

// NewHealth создаёт набор проб. Готовность включается владельцем процесса.
func NewHealth(budget time.Duration, checks ...Check) *Health {
	if budget <= 0 {
		panic("health requires a positive budget")
	}
	for _, check := range checks {
		if check == nil {
			panic("readiness check cannot be nil")
		}
	}
	return &Health{budget: budget, checks: append([]Check(nil), checks...)}
}

// SetAccepting задаёт готовность к приёму работы до старта и при остановке.
func (h *Health) SetAccepting(accepting bool) { h.accepting.Store(accepting) }

// Register подключает liveness и readiness.
func (h *Health) Register(router *Router) {
	router.mux.Handle("GET /health/live", router.wrap("health", "HealthLive", h.live))
	router.mux.Handle("GET /health/ready", router.wrap("health", "HealthReady", h.ready))
}

// live подтверждает доступность процесса.
func (h *Health) live(*http.Request) (Response, error) {
	return Response{Status: http.StatusOK, Body: healthStatus{Status: "Healthy"}}, nil
}

// ready подтверждает готовность приёма работы и доступность зависимостей.
func (h *Health) ready(request *http.Request) (Response, error) {
	if !h.accepting.Load() {
		return unavailable(), nil
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.budget)
	defer cancel()
	for _, check := range h.checks {
		if err := check(ctx); err != nil || ctx.Err() != nil {
			return unavailable(), nil
		}
	}
	if !h.accepting.Load() {
		return unavailable(), nil
	}
	return Response{Status: http.StatusOK, Body: healthStatus{Status: "Healthy"}}, nil
}

// healthStatus — тело успешной пробы.
type healthStatus struct {
	Status string `json:"status"`
}

// unavailable скрывает детали зависимостей от вызывающей стороны.
func unavailable() Response {
	return Response{Status: http.StatusServiceUnavailable,
		Body: problem{Code: "READINESS_NOT_READY", Message: "Service is not ready."}}
}
