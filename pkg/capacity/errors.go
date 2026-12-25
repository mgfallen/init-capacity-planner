// Package capacity — публичный фасад аналитического конвейера Initial Capacity
// Planning для встраивания в серверные приложения (в том числе через cgo/Panama).
//
// Пакет намеренно не использует глобальные коэффициенты модели и не пишет в
// stdout/stderr: каждый вызов полностью определяется входной спецификацией и
// опциями, поэтому Plan безопасен для конкурентных вызовов.
package capacity

import "fmt"

// Kind — класс ошибки фасада. Транспортный слой (C ABI, HTTP) отображает его
// в собственные коды, не разбирая текст сообщения.
type Kind int

const (
	// KindInvalidSpec — YAML не разобран или не прошёл Validate/Normalize.
	KindInvalidSpec Kind = iota + 1
	// KindUnsupported — запрошенный режим ещё не реализован.
	KindUnsupported
	// KindInternal — внутренняя ошибка конвейера.
	KindInternal
	// KindTimeout — конвейер не уложился в Options.Timeout.
	KindTimeout
)

// String возвращает стабильное машинное имя класса ошибки.
func (k Kind) String() string {
	switch k {
	case KindInvalidSpec:
		return "invalid_spec"
	case KindUnsupported:
		return "unsupported"
	case KindInternal:
		return "internal"
	case KindTimeout:
		return "timeout"
	default:
		return "unknown"
	}
}

// Error — типизированная ошибка фасада.
type Error struct {
	Kind Kind
	Msg  string
	Err  error
}

// Error реализует error.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return e.Msg + ": " + e.Err.Error()
	}
	return e.Msg
}

// Unwrap позволяет использовать errors.Is/As с исходной ошибкой.
func (e *Error) Unwrap() error { return e.Err }

func invalidSpec(err error) *Error {
	return &Error{Kind: KindInvalidSpec, Msg: "invalid capacity specification", Err: err}
}

func unsupported(msg string) *Error {
	return &Error{Kind: KindUnsupported, Msg: msg}
}

func internal(format string, args ...any) *Error {
	return &Error{Kind: KindInternal, Msg: fmt.Sprintf(format, args...)}
}
