package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

func newToolArgumentDecoder(data []byte) *json.Decoder {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	return decoder
}

const extraToolArgumentValue = "ожидался один JSON-объект аргументов"

func decodeToolArguments(data []byte, target any) error {
	decoder := newToolArgumentDecoder(data)
	if err := decoder.Decode(target); err != nil {
		return argumentDecodeError(err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New(extraToolArgumentValue)
	}
	return nil
}

// ArgumentCheckBeforeConnection returns the check for tools that reject unknown
// arguments even when the server cannot select a live connection.
func ArgumentCheckBeforeConnection(tool string) func([]byte) error {
	switch tool {
	case "analyze_subsystems":
		return decodeArgumentsAs[analyzeSubsystemsInput]
	case "get_form_structure":
		return decodeArgumentsAs[formInput]
	case "get_metadata_tree":
		return func(data []byte) error {
			if data == nil {
				return nil
			}
			return decodeArgumentsAs[metadataInput](data)
		}
	case "get_storage_structure":
		return decodeArgumentsAs[objectInput]
	case "execute_query":
		return decodeArgumentsAs[queryInput]
	case "validate_query":
		return decodeArgumentsAs[validateQueryInput]
	}
	return nil
}

func decodeArgumentsAs[T any](data []byte) error {
	var input T
	return decodeToolArguments(data, &input)
}
