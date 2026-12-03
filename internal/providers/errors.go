package providers

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode categorizes provider failures cleanly without false positives.
type ErrorCode string

const (
	ErrAuthRequired      ErrorCode = "AUTH_REQUIRED"
	ErrRateLimited       ErrorCode = "RATE_LIMITED"
	ErrChallengeRequired ErrorCode = "CHALLENGE_REQUIRED"
	ErrRegionUnavailable ErrorCode = "REGION_UNAVAILABLE"
	ErrModelUnavailable  ErrorCode = "MODEL_UNAVAILABLE"
	ErrPageChanged       ErrorCode = "PAGE_CHANGED"
	ErrEmptyResponse     ErrorCode = "EMPTY_RESPONSE"
	ErrGenerationTimeout ErrorCode = "GENERATION_TIMEOUT"
	ErrStreamRevised     ErrorCode = "STREAM_REVISED"
	ErrSessionClosed     ErrorCode = "SESSION_CLOSED"
	ErrUpstreamFailure   ErrorCode = "UPSTREAM_FAILURE"
)

// ProviderError represents a structured failure returned by an AI provider.
type ProviderError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Cause   error     `json:"-"`
}

func (e *ProviderError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return string(e.Code)
}

func (e *ProviderError) Unwrap() error {
	return e.Cause
}

// NewError builds a localized ProviderError with a clear explanation.
func NewError(code ErrorCode, cause error) *ProviderError {
	msg := defaultErrorMessage(code)
	if cause != nil && msg == "" {
		msg = cause.Error()
	}
	return &ProviderError{Code: code, Message: msg, Cause: cause}
}

func defaultErrorMessage(code ErrorCode) string {
	switch code {
	case ErrAuthRequired:
		return "Нужен повторный вход в сервис."
	case ErrRateLimited:
		return "Сервис ограничил частоту запросов. Повторите позже."
	case ErrChallengeRequired:
		return "Сайт требует проверки в окне браузера. Пройдите её самостоятельно."
	case ErrRegionUnavailable:
		return "Сервис недоступен для текущего региона или аккаунта."
	case ErrModelUnavailable:
		return "Выбранная модель недоступна в вашей сессии."
	case ErrPageChanged:
		return "Структура страницы изменилась: поле ввода или кнопка отправки не найдены."
	case ErrEmptyResponse:
		return "Сервис не вернул ответ ассистента."
	case ErrGenerationTimeout:
		return "Генерация не завершилась за отведённое время."
	case ErrStreamRevised:
		return "Сервис переписал уже переданный текст; поток остановлен без дублирования."
	case ErrSessionClosed:
		return "Сессия браузера закрыта."
	default:
		return "Ошибка обращения к провайдеру."
	}
}

// HTTPStatus maps a provider error to an appropriate HTTP status code.
func HTTPStatus(err error) int {
	var pe *ProviderError
	if !errors.As(err, &pe) {
		return http.StatusInternalServerError
	}
	switch pe.Code {
	case ErrAuthRequired:
		return http.StatusUnauthorized
	case ErrRateLimited:
		return http.StatusTooManyRequests
	case ErrChallengeRequired, ErrSessionClosed:
		return http.StatusServiceUnavailable
	case ErrRegionUnavailable:
		return http.StatusForbidden
	case ErrModelUnavailable:
		return http.StatusBadRequest
	case ErrGenerationTimeout:
		return http.StatusGatewayTimeout
	case ErrEmptyResponse, ErrPageChanged, ErrStreamRevised, ErrUpstreamFailure:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}
