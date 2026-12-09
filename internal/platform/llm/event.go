package llm

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"
)

type Event struct {
	LLMResponse
	ID                 string       `json:"id"`
	Timestamp          time.Time    `json:"timestamp"`
	InvocationID       string       `json:"invocationId"`
	Branch             string       `json:"branch,omitempty"`
	Author             string       `json:"author"`
	Actions            EventActions `json:"actions"`
	LongRunningToolIDs []string     `json:"longRunningToolIds,omitempty"`
}

type EventActions struct {
	StateDelta        map[string]any   `json:"stateDelta,omitempty"`
	ArtifactDelta     map[string]int64 `json:"artifactDelta,omitempty"`
	SkipSummarization bool             `json:"skipSummarization,omitempty"`
	TransferToAgent   string           `json:"transferToAgent,omitempty"`
	Escalate          bool             `json:"escalate,omitempty"`
}

func (a EventActions) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, 5)
	if a.StateDelta != nil {
		out["stateDelta"] = a.StateDelta
	}
	if a.ArtifactDelta != nil {
		out["artifactDelta"] = a.ArtifactDelta
	}
	if a.SkipSummarization {
		out["skipSummarization"] = true
	}
	if a.TransferToAgent != "" {
		out["transferToAgent"] = a.TransferToAgent
	}
	if a.Escalate {
		out["escalate"] = true
	}
	return json.Marshal(out)
}

func NewEvent(invocationID string) *Event {
	return &Event{
		ID:           "ev_" + strings.ToLower(rand.Text()),
		Timestamp:    time.Now().UTC(),
		InvocationID: invocationID,
		Actions: EventActions{
			StateDelta:    map[string]any{},
			ArtifactDelta: map[string]int64{},
		},
	}
}

func (e *Event) FunctionCalls() []*FunctionCall {
	if e == nil || e.Content == nil {
		return nil
	}
	var calls []*FunctionCall
	for _, part := range e.Content.Parts {
		if part != nil && part.FunctionCall != nil {
			calls = append(calls, part.FunctionCall)
		}
	}
	return calls
}

func (e *Event) HasFunctionCalls() bool {
	if e == nil || e.Content == nil {
		return false
	}
	for _, part := range e.Content.Parts {
		if part != nil && part.FunctionCall != nil {
			return true
		}
	}
	return false
}

func (e *Event) HasFunctionResponses() bool {
	if e == nil || e.Content == nil {
		return false
	}
	for _, part := range e.Content.Parts {
		if part != nil && part.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func (e *Event) IsFinalResponse() bool {
	if e == nil {
		return false
	}
	if e.Actions.SkipSummarization || len(e.LongRunningToolIDs) > 0 {
		return true
	}
	return !e.HasFunctionCalls() && !e.HasFunctionResponses() && !e.Partial
}
