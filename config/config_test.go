package config

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/0ne290/ArchLab.Go.Kernel/apperror"
)

// sampleDocument ограничивает схему для проверки строгости декодирования.
type sampleDocument struct {
	Name string
}

// TestDecode_UnexpectedDocument_ReturnsSafeFailure проверяет отказ строгого декодирования.
func TestDecode_UnexpectedDocument_ReturnsSafeFailure(t *testing.T) {
	tests := map[string]string{
		"unknown":   `{"Name":"private-value","Other":"private-value"}`,
		"case":      `{"name":"private-value"}`,
		"duplicate": `{"Name":"one","Name":"private-value"}`,
		"trailing":  `{"Name":"one"}{"Name":"private-value"}`,
		"null":      `null`,
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Decode[sampleDocument]([]byte(input))

			var failure *apperror.Error
			if got.Name != "" || !errors.As(err, &failure) || failure.Code() != FailureCode || len(failure.Issues()) != 1 {
				t.Fatal("expected a safe configuration error")
			}
			if strings.Contains(failure.Error()+failure.Issues()[0].Message, "private-value") {
				t.Fatal("configuration value escaped into the error")
			}
		})
	}
}

// TestResolveString_OnlyAllowedReference_ReturnsValue проверяет привязку ссылки к полю.
func TestResolveString_OnlyAllowedReference_ReturnsValue(t *testing.T) {
	inputs := map[string]string{"Password": "allowed-value", "Private": "other-value"}
	for _, invalid := range []string{
		`{"From":"Private"}`, `{"from":"Password"}`,
		`{"From":"Password","From":"Password"}`, `{"From":"Password","Other":1}`,
	} {
		if got, err := ResolveString(jsontext.Value(invalid), "Database.Password", "Password", inputs); err == nil || got != "" {
			t.Fatal("expected rejected reference")
		}
	}
	got, err := ResolveString(jsontext.Value(`{"From":"Password"}`), "Database.Password", "Password", inputs)
	if err != nil || got != "allowed-value" {
		t.Fatalf("allowed reference: %v", err)
	}
}
