// Package apperror задаёт категории отказов, стабильные коды и безопасные сообщения.
package apperror

import (
	"context"
	"errors"
	"strings"
)

// Kind определяет наблюдаемую семантику отказа.
type Kind uint8

const (
	// Internal означает непредвиденный отказ.
	Internal Kind = iota
	// Invalid означает некорректный ввод или нарушение инварианта.
	Invalid
	// NotFound означает отсутствие запрошенных данных.
	NotFound
	// Conflict означает подтверждённый конфликт состояния.
	Conflict
	// Deadline означает подтверждённый дедлайн владельца операции.
	Deadline
	// OutcomeUnknown означает, что исход commit необходимо сверить.
	OutcomeUnknown
)

// Issue описывает одно нарушение контракта ввода. Поля допускаются во внешнем ответе.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error несёт безопасное описание и исходную причину для errors.Is и errors.As.
type Error struct {
	kind    Kind
	code    string
	message string
	issues  []Issue
	cause   error
}

// New создаёт ошибку из кода и безопасного сообщения, заданных владельцем контракта.
func New(kind Kind, code, message string, cause error) *Error {
	if !ValidCode(code) {
		panic("application error requires an uppercase code")
	}
	return &Error{kind: kind, code: code, message: message, cause: cause}
}

// Validation возвращает агрегированный отказ проверки ввода.
func Validation(code string, issues []Issue) *Error {
	err := New(Invalid, code, "Validation failed.", nil)
	err.issues = append([]Issue(nil), issues...)
	return err
}

// Error возвращает описание без текста исходной причины.
func (e *Error) Error() string { return e.code + ": " + e.message }

// Unwrap открывает исходную причину для программной классификации.
func (e *Error) Unwrap() error { return e.cause }

// Kind возвращает семантику ошибки.
func (e *Error) Kind() Kind { return e.kind }

// Code возвращает стабильный код ошибки.
func (e *Error) Code() string { return e.code }

// Message возвращает безопасное описание.
func (e *Error) Message() string { return e.message }

// Issues возвращает копию списка нарушений.
func (e *Error) Issues() []Issue { return append([]Issue(nil), e.issues...) }

// ValidCode проверяет код в формате SCREAMING_SNAKE_CASE.
func ValidCode(code string) bool {
	if len(code) == 0 || code[0] < 'A' || code[0] > 'Z' ||
		strings.HasSuffix(code, "_") || strings.Contains(code, "__") {
		return false
	}
	for _, character := range code {
		if !(character >= 'A' && character <= 'Z') &&
			!(character >= '0' && character <= '9') && character != '_' {
			return false
		}
	}
	return true
}

// Cancelled определяет отмену работы исходным контекстом, сохраняя значимые ошибки.
func Cancelled(ctx context.Context, err error) bool {
	var failure *Error
	if errors.As(err, &failure) {
		return false
	}
	return err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err())
}

// Outcome возвращает ограниченную категорию и безопасный код для диагностики.
func Outcome(ctx context.Context, err error) (outcome, code string) {
	if err == nil {
		return "success", ""
	}
	if Cancelled(ctx, err) {
		return "cancelled", ""
	}
	var failure *Error
	if !errors.As(err, &failure) {
		return "unexpected", "INTERNAL_ERROR"
	}
	switch failure.Kind() {
	case Invalid, NotFound, Conflict:
		return "expected", failure.Code()
	default:
		return "unexpected", failure.Code()
	}
}
