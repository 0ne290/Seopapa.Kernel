package operation

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
)

// observerFunc подменяет диагностическую границу pipeline.
type observerFunc func(context.Context, string) (context.Context, func(string, string))

// ObserveOperation вызывает диагностическую подмену теста.
func (f observerFunc) ObserveOperation(ctx context.Context, name string) (context.Context, func(string, string)) {
	return f(ctx, name)
}

// TestOperation_InvalidInput_AggregatesBeforeHandler проверяет валидацию и обход транзакционного handler.
func TestOperation_InvalidInput_AggregatesBeforeHandler(t *testing.T) {
	var outcome string
	observer := observerFunc(func(ctx context.Context, _ string) (context.Context, func(string, string)) {
		return ctx, func(result, _ string) { outcome = result }
	})
	first := apperror.Issue{Code: "FIRST_INVALID", Message: "First field invalid."}
	second := apperror.Issue{Code: "SECOND_INVALID", Message: "Second field invalid."}
	operation := New(observer, "UnitOperation", "OPERATION_VALIDATION_FAILED",
		func(context.Context, string) (int, error) {
			t.Error("handler ran on invalid input")
			return 1, nil
		},
		func(string) []apperror.Issue { return []apperror.Issue{first} },
		func(string) []apperror.Issue { return []apperror.Issue{second} },
	)

	result, err := operation(t.Context(), "")

	var failure *apperror.Error
	if result != 0 || outcome != "expected" || !errors.As(err, &failure) || failure.Code() != "OPERATION_VALIDATION_FAILED" ||
		!reflect.DeepEqual(failure.Issues(), []apperror.Issue{first, second}) {
		t.Fatalf("result = %d, error = %v", result, err)
	}
}
