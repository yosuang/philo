package events

import "encoding/json"

type Delta struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

type MessageRef struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
}

type MessageError struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
	Message   string `json:"message"`
	Code      string `json:"code,omitempty"`
}

func WithType(eventType string, payload any) (map[string]any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	out["type"] = eventType
	return out, nil
}
