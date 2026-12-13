// Package config загружает строгий JSON и разрешает именованные входы.
package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
)

// FailureCode обозначает отказ проверки конфигурации запуска.
const FailureCode = "CONFIGURATION_VALIDATION_FAILED"

// Decode читает ровно один JSON-объект. Диагностика парсера остаётся за границей ошибки.
func Decode[T any](raw []byte) (T, error) {
	var document T
	if len(raw) == 0 || len(raw) > 1024*1024 || jsontext.Value(raw).Kind() != '{' {
		return document, invalid("CONFIGURATION_DOCUMENT_INVALID", "Provide a JSON configuration object up to 1 MiB.")
	}
	if err := json.Unmarshal(raw, &document, json.RejectUnknownMembers(true)); err != nil {
		var zero T
		return zero, invalid("CONFIGURATION_DOCUMENT_INVALID", "The JSON configuration does not match the document schema.")
	}
	return document, nil
}

// ResolveString читает строку, null или ссылку на вход, разрешённый для этого поля.
func ResolveString(value jsontext.Value, field, allowed string, inputs map[string]string) (string, error) {
	switch value.Kind() {
	case 0, 'n':
		return "", nil
	case '"':
		var result string
		if err := json.Unmarshal(value, &result); err == nil {
			return result, nil
		}
	case '{':
		var reference struct {
			From string
		}
		if err := json.Unmarshal(value, &reference, json.RejectUnknownMembers(true)); err == nil &&
			allowed != "" && reference.From == allowed {
			return inputs[allowed], nil
		}
	}
	return "", invalid("CONFIGURATION_INPUT_INVALID", field+" must be a string or reference the allowed input "+allowed+".")
}

// invalid создаёт безопасный отказ декодирования или разрешения входа.
func invalid(code, message string) error {
	return apperror.Validation(FailureCode, []apperror.Issue{{Code: code, Message: message}})
}
