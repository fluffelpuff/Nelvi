package store

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ComposeLogic holds the values and actions of a page as plain data. The Core
// generates Nexa from it on publication; authors never supply source code.
type ComposeLogic struct {
	State   map[string]json.RawMessage    `json:"state"`
	Actions map[string][]ComposeLogicStep `json:"actions"`
}

type ComposeLogicStep struct {
	Type   string          `json:"type"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value,omitempty"`
	Amount *int            `json:"amount,omitempty"`
}

var composeLogicName = regexp.MustCompile(`^[a-z][a-zA-Z0-9_-]{0,31}$`)

func validComposeLogicName(key string) bool {
	return composeLogicName.MatchString(key) && key != "constructor" && key != "prototype" && key != "toString" && key != "valueOf"
}

// Only primitive, bounded values. Numbers must be finite integral values;
// no floats, arrays, objects, nulls, functions, or user-supplied expressions.
func composeLogicScalar(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || len(raw) > 512 || !json.Valid(raw) {
		return "", false
	}
	switch raw[0] {
	case '"':
		var value string
		if json.Unmarshal(raw, &value) != nil || len(value) > 240 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", false
		}
		return "string", true
	case 't', 'f':
		var value bool
		if json.Unmarshal(raw, &value) != nil {
			return "", false
		}
		return "boolean", true
	default:
		if raw[0] < '0' || raw[0] > '9' && raw[0] != '-' {
			return "", false
		}
		if bytes.ContainsAny(raw, ".eE") {
			return "", false
		}
		value, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || value < -1000000 || value > 1000000 {
			return "", false
		}
		return "number", true
	}
}

func validComposeLogic(p *ComposeLogic) bool {
	if p == nil {
		return true
	}
	if p.State == nil || p.Actions == nil || len(p.State) > 32 || len(p.Actions) > 16 {
		return false
	}
	kinds := make(map[string]string, len(p.State))
	for key, value := range p.State {
		if !validComposeLogicName(key) {
			return false
		}
		kind, ok := composeLogicScalar(value)
		if !ok {
			return false
		}
		kinds[key] = kind
	}
	total := 0
	for name, steps := range p.Actions {
		if !validComposeLogicName(name) || len(steps) == 0 || len(steps) > 8 {
			return false
		}
		total += len(steps)
		if total > 64 {
			return false
		}
		for _, step := range steps {
			kind, exists := kinds[step.Key]
			if !exists {
				return false
			}
			switch step.Type {
			case "set":
				actual, ok := composeLogicScalar(step.Value)
				if !ok || actual != kind || step.Amount != nil {
					return false
				}
			case "toggle":
				if kind != "boolean" || step.Value != nil || step.Amount != nil {
					return false
				}
			case "increment":
				if kind != "number" || step.Value != nil || step.Amount == nil || *step.Amount == 0 || *step.Amount < -10 || *step.Amount > 10 {
					return false
				}
			case "reset":
				if step.Value != nil || step.Amount != nil {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

func cloneComposeLogic(p *ComposeLogic) *ComposeLogic {
	if p == nil {
		return nil
	}
	out := &ComposeLogic{State: make(map[string]json.RawMessage, len(p.State)), Actions: make(map[string][]ComposeLogicStep, len(p.Actions))}
	for k, v := range p.State {
		out.State[k] = append(json.RawMessage(nil), v...)
	}
	for k, steps := range p.Actions {
		copySteps := make([]ComposeLogicStep, len(steps))
		for i, step := range steps {
			copySteps[i] = step
			copySteps[i].Value = append(json.RawMessage(nil), step.Value...)
			if step.Amount != nil {
				amount := *step.Amount
				copySteps[i].Amount = &amount
			}
		}
		out.Actions[k] = copySteps
	}
	return out
}
