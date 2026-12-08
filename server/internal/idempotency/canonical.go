package idempotency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
)

const HashVersion = 1

func Hash(v any) (string, error) {
	body, err := Canonical(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func Canonical(v any) ([]byte, error) {
	norm, err := normalize(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(norm); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func SubmitPayload(content string, options map[string]any) map[string]any {
	if options == nil {
		options = map[string]any{}
	}
	return map[string]any{"content": content, "options": options}
}

func ParseOptions(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("options must be a JSON object")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("options must be a JSON object")
	}
	norm, err := normalize(obj)
	if err != nil {
		return nil, err
	}
	out, ok := norm.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("options must be a JSON object")
	}
	return out, nil
}

func normalize(v any) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for key := range t {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(t))
		for _, key := range keys {
			child, err := normalize(t[key])
			if err != nil {
				return nil, err
			}
			out[key] = child
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i := range t {
			child, err := normalize(t[i])
			if err != nil {
				return nil, err
			}
			out[i] = child
		}
		return out, nil
	case json.Number, string, bool, nil, float64, int, int64:
		return t, nil
	default:
		return nil, fmt.Errorf("cannot canonicalize %T", v)
	}
}
