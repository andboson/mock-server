package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
)

// JSONMessage is a JSON value carried as raw JSON text, decoded from both JSON and YAML.
type JSONMessage []byte

// UnmarshalJSON stores the value's raw JSON text.
func (m *JSONMessage) UnmarshalJSON(data []byte) error {
	*m = bytes.Clone(data) // data belongs to the decoder, which reuses it
	return nil
}

// MarshalJSON writes the raw JSON text unchanged.
func (m JSONMessage) MarshalJSON() ([]byte, error) {
	if len(m) == 0 {
		return []byte("null"), nil
	}

	return m, nil
}

// UnmarshalYAML converts the YAML value into JSON text.
func (m *JSONMessage) UnmarshalYAML(unmarshal func(any) error) error {
	var v any
	if err := unmarshal(&v); err != nil {
		return err
	}

	data, err := json.Marshal(yamlToJSON(v))
	if err != nil {
		return fmt.Errorf("converting value to JSON: %w", err)
	}

	*m = data
	return nil
}

// UnmarshalText stores text as a JSON string. yaml.v2 takes a quoted "null" or "~" for a
// null and skips UnmarshalYAML, but still calls this.
func (m *JSONMessage) UnmarshalText(text []byte) error {
	data, err := json.Marshal(string(text))
	if err != nil {
		return fmt.Errorf("converting value to JSON: %w", err)
	}

	*m = data
	return nil
}

// yamlToJSON converts values yaml.v2 or yaml.v3 produces into ones encoding/json can
// marshal: mapping keys become strings and containers are walked recursively.
func yamlToJSON(v any) any {
	switch t := v.(type) {
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[fmt.Sprint(k)] = yamlToJSON(val)
		}

		return m
	case map[string]any: // yaml.v3
		for k, val := range t {
			t[k] = yamlToJSON(val)
		}

		return t
	case []any:
		for i, val := range t {
			t[i] = yamlToJSON(val)
		}

		return t
	default:
		return v
	}
}

// decodeJSONValue decodes exactly one JSON value from r, keeping numbers as
// json.Number so they compare by value without losing precision.
func decodeJSONValue(r io.Reader) (any, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON value")
	}

	return v, nil
}

// jsonSubsetMatch reports whether got covers expected: objects match as a
// subset (extra keys in got are ignored), arrays need the same length and
// order with elements matched recursively, numbers compare by value, and all
// other values compare by equality.
func jsonSubsetMatch(expected, got any) bool {
	switch exp := expected.(type) {
	case map[string]any:
		gotObj, ok := got.(map[string]any)
		if !ok {
			return false
		}

		for k, v := range exp {
			gotVal, ok := gotObj[k]
			if !ok || !jsonSubsetMatch(v, gotVal) {
				return false
			}
		}

		return true
	case []any:
		gotArr, ok := got.([]any)
		if !ok || len(gotArr) != len(exp) {
			return false
		}

		for i := range exp {
			if !jsonSubsetMatch(exp[i], gotArr[i]) {
				return false
			}
		}

		return true
	case json.Number:
		gotNum, ok := got.(json.Number)
		return ok && numbersEqual(exp, gotNum)
	default:
		return expected == got
	}
}

// numbersEqual compares two JSON numbers by value, so 1 matches 1.0.
// big.Float keeps huge exponents (1e99999999) cheap, and 1024 bits keep
// integers below 2^1024 and decimals up to ~308 significant digits exact.
func numbersEqual(a, b json.Number) bool {
	ra, okA := new(big.Float).SetPrec(1024).SetString(a.String())
	rb, okB := new(big.Float).SetPrec(1024).SetString(b.String())
	if !okA || !okB {
		// Exponents beyond big.Float's range: compare the literals instead.
		return a == b
	}

	return ra.Cmp(rb) == 0
}
