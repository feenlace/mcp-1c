package configure

import "errors"

type inputError struct {
	field string
	err   error
}

func (e inputError) Error() string { return e.err.Error() }
func (e inputError) Unwrap() error { return e.err }

func inputErrors(err error) map[string]string {
	var input inputError
	if errors.As(err, &input) {
		return map[string]string{input.field: input.Error()}
	}
	return nil
}
