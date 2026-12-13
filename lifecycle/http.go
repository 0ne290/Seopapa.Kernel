// Package lifecycle управляет остановкой процесса и принадлежностью ресурсов.
package lifecycle

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// Serve выполняет сервер до ошибки или сигнала и последовательно освобождает ресурсы.
// setReady отмечает допуск новых операций. cleanup получает оставшийся бюджет.
func Serve(ctx context.Context, listener net.Listener, server *http.Server, budget time.Duration,
	setReady func(bool), cleanup func(context.Context) error) error {
	if budget <= 0 || setReady == nil || cleanup == nil {
		panic("HTTP lifecycle requires a positive budget, readiness and cleanup")
	}
	served := make(chan error, 1)
	setReady(ctx.Err() == nil)
	go func() { served <- server.Serve(listener) }()

	var serveErr error
	serveReturned := false
	select {
	case serveErr = <-served:
		serveReturned = true
	case <-ctx.Done():
	}
	setReady(false)
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
	defer cancel()
	shutdownErr := server.Shutdown(shutdown)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, server.Close())
	}
	if !serveReturned {
		serveErr = <-served
	}
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(serveErr, shutdownErr, cleanup(shutdown))
}
