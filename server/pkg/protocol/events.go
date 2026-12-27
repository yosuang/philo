package protocol

import "encoding/json"

type SubscribeCommand struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
}

type SubscribedFrame struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
}

type ErrorFrame struct {
	Type  string    `json:"type"`
	Error ErrorBody `json:"error"`
}

type DeltaEvent struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
	Text      string `json:"text"`
}

type MessageRefEvent struct {
	Type      string `json:"type"`
	MessageID string `json:"messageId"`
	SessionID string `json:"sessionId"`
}

type MessageErrorEvent struct {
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
