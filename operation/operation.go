// Package operation собирает типизированный путь от ввода до прикладного обработчика.
package operation

import (
	"context"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
)

// Handler принимает вход операции и возвращает её результат.
type Handler[I, O any] func(context.Context, I) (O, error)

// Validator синхронно проверяет вход операции и возвращает безопасные нарушения.
type Validator[I any] func(I) []apperror.Issue

// Observer открывает диагностику операции и завершает её с ограниченным исходом.
// Pipeline использует этот контракт, чтобы наблюдаемость работала поверх любого исполнителя.
type Observer interface {
	ObserveOperation(context.Context, string) (context.Context, func(outcome, code string))
}

// New связывает наблюдаемость, проверку ввода и прикладную работу в одну точку входа.
// Handler может включать транзакционную политику. Она вызывается после валидации.
func New[I, O any](observer Observer, name, validationCode string,
	handle Handler[I, O], validators ...Validator[I]) Handler[I, O] {
	if observer == nil || name == "" || handle == nil || !apperror.ValidCode(validationCode) {
		panic("operation requires telemetry, name, validation code and handler")
	}
	validators = append([]Validator[I](nil), validators...)
	for _, validate := range validators {
		if validate == nil {
			panic("operation validator cannot be nil")
		}
	}
	return func(ctx context.Context, input I) (result O, err error) {
		ctx, finish := observer.ObserveOperation(ctx, name)
		outcome, code := "unexpected", "OPERATION_PANIC"
		defer func() { finish(outcome, code) }()

		result, err = execute(ctx, input, validationCode, handle, validators)
		outcome, code = apperror.Outcome(ctx, err)
		return result, err
	}
}

// execute останавливает работу при отмене или агрегированном отказе валидации.
func execute[I, O any](ctx context.Context, input I, validationCode string,
	handle Handler[I, O], validators []Validator[I]) (O, error) {
	var zero O
	var issues []apperror.Issue
	for _, validate := range validators {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		issues = append(issues, validate(input)...)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if len(issues) != 0 {
		return zero, apperror.Validation(validationCode, issues)
	}
	return handle(ctx, input)
}
