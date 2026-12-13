package postgres

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// stubTransaction отслеживает завершение без соединения с PostgreSQL.
type stubTransaction struct {
	actions     []string
	commitError error
	rollback    context.Context
}

// Exec записывает вызов изменения.
func (tx *stubTransaction) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	tx.actions = append(tx.actions, "exec")
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

// QueryRow защищает подмену от случайного использования в проверке записи.
func (*stubTransaction) QueryRow(context.Context, string, ...any) pgx.Row {
	panic("unexpected read")
}

// Commit записывает результат завершения транзакции.
func (tx *stubTransaction) Commit(context.Context) error {
	tx.actions = append(tx.actions, "commit")
	return tx.commitError
}

// Rollback сохраняет контекст и состояние очистки на момент вызова.
func (tx *stubTransaction) Rollback(ctx context.Context) error {
	if ctx.Err() != nil {
		tx.actions = append(tx.actions, "cancelled-rollback")
	} else {
		tx.actions = append(tx.actions, "rollback")
	}
	tx.rollback = ctx
	return nil
}

// testRunner направляет открытие транзакции в подмену.
func testRunner(tx *stubTransaction) *Runner {
	return NewRunner(func(_ context.Context, options pgx.TxOptions) (Transaction, error) {
		tx.actions = append(tx.actions, "begin:"+string(options.IsoLevel))
		return tx, nil
	}, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second)
}

// TestWithin_Success_CommitsOnce проверяет запись и commit с выбранной изоляцией.
func TestWithin_Success_CommitsOnce(t *testing.T) {
	tx := &stubTransaction{}
	runner := testRunner(tx)

	err := runner.Within(t.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(ctx context.Context, db Executor) error {
		if _, ok := db.(Transaction); ok {
			t.Error("work must not receive commit or rollback")
		}
		_, err := db.Exec(ctx, "statement")
		return err
	})

	want := []string{"begin:read committed", "exec", "commit"}
	if err != nil || !slices.Equal(tx.actions, want) {
		t.Fatalf("actions = %v, error = %v", tx.actions, err)
	}
}

// TestWithin_WorkCancelled_RollsBackWithLiveContext проверяет отделённый бюджет очистки.
func TestWithin_WorkCancelled_RollsBackWithLiveContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tx := &stubTransaction{}
	runner := testRunner(tx)

	err := runner.Within(ctx, pgx.TxOptions{}, func(context.Context, Executor) error {
		cancel()
		return nil
	})

	want := []string{"begin:", "rollback"}
	if !errors.Is(err, context.Canceled) || !slices.Equal(tx.actions, want) {
		t.Fatalf("actions = %v, error = %v", tx.actions, err)
	}
	if _, ok := tx.rollback.Deadline(); !ok {
		t.Fatal("rollback must have a cleanup deadline")
	}
}

// TestWithin_CommitFailure_ClassifiesWithoutRetry проверяет известный и неизвестный исходы.
func TestWithin_CommitFailure_ClassifiesWithoutRetry(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		code string
	}{
		{"unique", &pgconn.PgError{Code: "23505"}, "DATABASE_UNIQUE_VIOLATION"},
		{"connection", io.ErrUnexpectedEOF, "TRANSACTION_OUTCOME_UNKNOWN"},
		{"cancelled", context.Canceled, "TRANSACTION_OUTCOME_UNKNOWN"},
		{"server_unknown", &pgconn.PgError{Code: "40003"}, "TRANSACTION_OUTCOME_UNKNOWN"},
		{"confirmed_rollback", pgx.ErrTxCommitRollback, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := &stubTransaction{commitError: tt.err}
			runner := testRunner(tx)

			err := runner.Within(t.Context(), pgx.TxOptions{}, func(context.Context, Executor) error { return nil })

			var failure *apperror.Error
			if !errors.Is(err, tt.err) || !slices.Equal(tx.actions, []string{"begin:", "commit", "rollback"}) {
				t.Fatalf("actions = %v, error = %v", tx.actions, err)
			}
			if tt.code == "" && errors.As(err, &failure) ||
				tt.code != "" && (!errors.As(err, &failure) || failure.Code() != tt.code) {
				t.Fatalf("error = %v, expected code %q", err, tt.code)
			}
		})
	}
}

// TestWithin_ActiveTransaction_RejectsNestedBegin проверяет отсутствие второго begin.
func TestWithin_ActiveTransaction_RejectsNestedBegin(t *testing.T) {
	tx := &stubTransaction{}
	runner := testRunner(tx)
	unexpected := func(context.Context, Executor) error {
		t.Fatal("nested work was called")
		return nil
	}

	err := runner.Within(t.Context(), pgx.TxOptions{}, func(ctx context.Context, _ Executor) error {
		return runner.Within(ctx, pgx.TxOptions{}, unexpected)
	})

	var failure *apperror.Error
	if !errors.As(err, &failure) || failure.Code() != "NESTED_TRANSACTION" ||
		!slices.Equal(tx.actions, []string{"begin:", "rollback"}) {
		t.Fatalf("actions = %v, error = %v", tx.actions, err)
	}
}
