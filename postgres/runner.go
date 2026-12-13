// Package postgres управляет выполнением операций в транзакции PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Executor представляет SQL-возможности репозитория в пределах его работы.
type Executor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Reader представляет узкий контракт SQL-чтения для адаптера запроса.
type Reader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Transaction доступна владельцу commit и rollback.
type Transaction interface {
	Executor
	Commit(context.Context) error
	Rollback(context.Context) error
}

// Begin открывает транзакцию с выбранным режимом.
type Begin func(context.Context, pgx.TxOptions) (Transaction, error)

// Work получает исполнитель, ограниченный временем выполнения callback.
type Work func(context.Context, Executor) error

// Runner владеет завершением каждой начатой транзакции.
type Runner struct {
	begin          Begin
	logger         *slog.Logger
	cleanupTimeout time.Duration
}

// NewRunner принимает фабрику транзакций и положительный бюджет очистки.
func NewRunner(begin Begin, logger *slog.Logger, cleanupTimeout time.Duration) *Runner {
	if begin == nil || logger == nil || cleanupTimeout <= 0 {
		panic("postgres runner requires begin, logger and positive cleanup timeout")
	}
	return &Runner{begin: begin, logger: logger, cleanupTimeout: cleanupTimeout}
}

// activeKey отмечает участие в runner. SQL-исполнитель через контекст не передаётся.
type activeKey struct{}

// Within открывает одну транзакцию и выполняет работу без автоматического повтора.
func (r *Runner) Within(ctx context.Context, options pgx.TxOptions, work Work) error {
	if ctx.Value(activeKey{}) != nil {
		return apperror.New(apperror.Internal, "NESTED_TRANSACTION", "A transaction is already active.", nil)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := r.begin(ctx, options)
	if err != nil {
		return classify(err, false)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.cleanupTimeout)
		defer cancel()
		if rollbackErr := tx.Rollback(cleanup); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			r.logger.ErrorContext(cleanup, "PostgreSQL rollback failed", "code", "ROLLBACK_FAILED", "error_type", fmt.Sprintf("%T", rollbackErr))
		}
	}()
	ctx = context.WithValue(ctx, activeKey{}, true)
	if err := work(ctx, executor{tx: tx}); err != nil {
		return classify(err, false)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return classify(err, true)
	}
	committed = true
	return nil
}

// executor скрывает Commit и Rollback даже при приведении к интерфейсу.
type executor struct{ tx Transaction }

// Exec выполняет SQL через активную транзакцию.
func (e executor) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return e.tx.Exec(ctx, sql, args...)
}

// QueryRow читает одну строку через активную транзакцию.
func (e executor) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return e.tx.QueryRow(ctx, sql, args...)
}

// classify различает известные конфликты и неопределённый исход commit.
func classify(err error, committing bool) error {
	var applicationError *apperror.Error
	if errors.As(err, &applicationError) {
		return err
	}
	var server *pgconn.PgError
	if errors.As(err, &server) {
		code := conflictCode(server.Code)
		if code != "" {
			return apperror.New(apperror.Conflict, code, "The operation conflicted with database state.", err)
		}
		if !committing || (!strings.HasPrefix(server.Code, "08") && server.Code != "40003" && server.Code != "57014") {
			return err
		}
	}
	if committing && !errors.Is(err, pgx.ErrTxCommitRollback) && !errors.Is(err, pgx.ErrTxClosed) &&
		!pgconn.SafeToRetry(err) {
		return apperror.New(apperror.OutcomeUnknown, "TRANSACTION_OUTCOME_UNKNOWN", "The transaction outcome could not be confirmed.", err)
	}
	return err
}

// conflictCode переводит проверенные SQLSTATE в прикладные коды.
func conflictCode(state string) string {
	switch state {
	case "40001":
		return "DATABASE_SERIALIZATION_FAILURE"
	case "40P01":
		return "DATABASE_DEADLOCK"
	case "55P03":
		return "DATABASE_LOCK_UNAVAILABLE"
	case "23505":
		return "DATABASE_UNIQUE_VIOLATION"
	case "23P01":
		return "DATABASE_EXCLUSION_VIOLATION"
	default:
		return ""
	}
}
