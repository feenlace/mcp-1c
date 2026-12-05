package tools

import (
	"encoding/json"
	"strconv"
	"strings"
)

// JSONInteger accepts JSON Schema integers without rounding a decimal through float64.
type JSONInteger int
type jsonSpacing JSONInteger

func (i *JSONInteger) UnmarshalJSON(data []byte) error {
	return i.unmarshalJSON(data, "limit")
}

func (i *jsonSpacing) UnmarshalJSON(data []byte) error {
	return (*JSONInteger)(i).unmarshalJSON(data, "spacing")
}

func (i *JSONInteger) unmarshalJSON(data []byte, field string) error {
	value := int(*i)
	decodeErr := json.Unmarshal(data, &value)
	if decodeErr == nil {
		*i = JSONInteger(value)
		return nil
	}
	if typeErr, ok := decodeErr.(*json.UnmarshalTypeError); ok {
		typeErr.Field = field
	}
	if len(data) == 0 || (data[0] != '-' && (data[0] < '0' || data[0] > '9')) {
		return decodeErr
	}

	literal := string(data)
	mantissa, exponentText := literal, ""
	if at := strings.IndexAny(literal, "eE"); at >= 0 {
		mantissa, exponentText = literal[:at], literal[at+1:]
	}
	sign := ""
	if strings.HasPrefix(mantissa, "-") {
		sign, mantissa = "-", mantissa[1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		*i = 0
		return nil
	}
	exponent := 0
	if exponentText != "" {
		var err error
		exponent, err = strconv.Atoi(exponentText)
		if err != nil || exponent > len(data)+20 || exponent < -len(data)-20 {
			return decodeErr
		}
	}
	scale := exponent - len(fraction)
	if scale < 0 {
		cut := len(digits) + scale
		if cut <= 0 || strings.Trim(digits[cut:], "0") != "" {
			return decodeErr
		}
		digits = digits[:cut]
	} else {
		if len(digits)+scale > 19 {
			return decodeErr
		}
		digits += strings.Repeat("0", scale)
	}
	n, parseErr := strconv.ParseInt(sign+digits, 10, strconv.IntSize)
	if parseErr != nil {
		return decodeErr
	}
	*i = JSONInteger(n)
	return nil
}
