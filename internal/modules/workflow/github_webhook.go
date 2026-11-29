package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	gatewaywebhook "github.com/anggasct/aura/internal/platform/webhook"
)

const GitHubWebhookSource = "github"

const maxGitHubNormalizedPayloadBytes = 4096

type GitHubWebhookEvent struct {
	EventType  string
	ExternalID string
	Payload    json.RawMessage
}

type GitHubWebhookAdapter struct {
	store   *Store
	runtime durable.Runtime
	logger  *slog.Logger
}

func NewGitHubWebhookAdapter(store *Store, runtime durable.Runtime, logger *slog.Logger) (*GitHubWebhookAdapter, error) {
	if store == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "github adapter requires a workflow store")
	}
	if runtime == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "github adapter requires a durable runtime")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &GitHubWebhookAdapter{store: store, runtime: runtime, logger: logger}, nil
}

func decodeGitHubDocument(body []byte) map[string]json.RawMessage {
	var document map[string]json.RawMessage
	if json.Unmarshal(body, &document) != nil {
		return nil
	}
	return document
}

func NormalizeGitHubWebhook(body []byte) (GitHubWebhookEvent, bool, error) {
	document := decodeGitHubDocument(body)
	if document == nil {
		return GitHubWebhookEvent{}, false, nil
	}
	repository, ok := document["repository"]
	if !ok {
		return GitHubWebhookEvent{}, false, nil
	}
	suite, hasSuite := document["check_suite"]
	run, hasRun := document["check_run"]
	if !hasSuite && !hasRun {
		return GitHubWebhookEvent{}, false, nil
	}
	action, err := gitHubStringField(document, "action", 64)
	if err != nil || action == "" {
		return GitHubWebhookEvent{}, true, gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github event carries no action")
	}
	repo, err := gitHubStringFieldAt(repository, "full_name", 128)
	if err != nil || repo == "" || !strings.Contains(repo, "/") {
		return GitHubWebhookEvent{}, true, gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github event carries no repository")
	}
	entity := "check_suite"
	entityBody := suite
	if hasRun {
		entity = "check_run"
		entityBody = run
	}
	externalID, err := gitHubExternalIDFor(repo, entityBody)
	if err != nil {
		return GitHubWebhookEvent{}, true, err
	}
	payload, err := gitHubSignalPayloadFor(entityBody)
	if err != nil {
		return GitHubWebhookEvent{}, true, err
	}
	return GitHubWebhookEvent{EventType: entity + "." + action, ExternalID: externalID, Payload: payload}, true, nil
}

func gitHubExternalIDFor(repo string, entityBody json.RawMessage) (string, error) {
	var entity struct {
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
		HeadSHA string `json:"head_sha"`
	}
	if err := json.Unmarshal(entityBody, &entity); err != nil {
		return "", gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github event body is not decodable")
	}
	if len(entity.PullRequests) > 0 && entity.PullRequests[0].Number > 0 {
		return fmt.Sprintf("%s#%d", repo, entity.PullRequests[0].Number), nil
	}
	if entity.HeadSHA == "" || len(entity.HeadSHA) > 64 {
		return "", gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github event names neither a pull request nor a commit")
	}
	return repo + "@" + entity.HeadSHA, nil
}

func gitHubSignalPayloadFor(entityBody json.RawMessage) (json.RawMessage, error) {
	var entity struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		HeadSHA    string `json:"head_sha"`
		HTMLURL    string `json:"html_url"`
	}
	if err := json.Unmarshal(entityBody, &entity); err != nil {
		return nil, gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github event body is not decodable")
	}
	payload, err := json.Marshal(map[string]string{
		"status":     truncGitHubField(entity.Status, 32),
		"conclusion": truncGitHubField(entity.Conclusion, 32),
		"head_sha":   truncGitHubField(entity.HeadSHA, 64),
		"html_url":   truncGitHubField(entity.HTMLURL, 512),
	})
	if err != nil {
		return nil, gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github signal payload is not encodable")
	}
	if len(payload) > maxGitHubNormalizedPayloadBytes {
		return nil, gatewaywebhook.Errorf(gatewaywebhook.ErrorCodeInvalidRequest, "github signal payload exceeds the bound")
	}
	return payload, nil
}

func gitHubStringField(document map[string]json.RawMessage, name string, limit int) (string, error) {
	raw, ok := document[name]
	if !ok {
		return "", nil
	}
	return gitHubStringFieldAt(raw, "", limit)
}

func gitHubStringFieldAt(raw json.RawMessage, name string, limit int) (string, error) {
	if name != "" {
		var document map[string]json.RawMessage
		if err := json.Unmarshal(raw, &document); err != nil {
			return "", err
		}
		raw = document[name]
	}
	if len(raw) == 0 {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return truncGitHubField(value, limit), nil
}

func truncGitHubField(value string, limit int) string {
	if len(value) > limit {
		return value[:limit]
	}
	return value
}

func gitHubEventDocument(event *gatewaywebhook.AcceptedEvent) []byte {
	if len(event.Envelope.Payload) > 0 {
		return event.Envelope.Payload
	}
	return event.Body
}

func gitHubEventDedupeKey(event *gatewaywebhook.AcceptedEvent) string {
	if event.Envelope.EventID != "" {
		return event.Envelope.EventID
	}
	return event.BodyDigest
}

func (a *GitHubWebhookAdapter) Handle(ctx context.Context, event *gatewaywebhook.AcceptedEvent) (bool, gatewaywebhook.ExecutionRef, error) {
	if event == nil {
		return false, gatewaywebhook.ExecutionRef{}, nil
	}
	document := gitHubEventDocument(event)
	if len(document) == 0 {
		return false, gatewaywebhook.ExecutionRef{}, nil
	}
	normalized, isGitHub, err := NormalizeGitHubWebhook(document)
	if err != nil {
		return true, gatewaywebhook.ExecutionRef{}, err
	}
	if !isGitHub {
		return false, gatewaywebhook.ExecutionRef{}, nil
	}
	binding, err := a.store.ResolveCorrelation(ctx, GitHubWebhookSource, normalized.EventType, normalized.ExternalID, "")
	if err != nil {
		if fault.HasCode(err, ErrorCodeCorrelationUnmatched) {
			a.logger.WarnContext(ctx, "github event matches no workflow",
				"component", "github",
				"event_type", normalized.EventType,
				"external_id", normalized.ExternalID,
				"body_digest", event.BodyDigest,
			)
			return true, gatewaywebhook.ExecutionRef{ExecutionID: "unmatched"}, nil
		}
		return true, gatewaywebhook.ExecutionRef{}, err
	}
	delivery := &Correlation{
		Source:     binding.Source,
		EventType:  binding.EventType,
		ExternalID: binding.ExternalID,
		RunID:      binding.RunID,
		SignalName: binding.SignalName,
		DedupeKey:  gitHubEventDedupeKey(event),
	}
	if err := a.store.BindCorrelation(ctx, delivery); err != nil {
		if fault.HasCode(err, ErrorCodeCorrelationConflict) {
			return true, gatewaywebhook.ExecutionRef{ExecutionID: binding.RunID}, nil
		}
		return true, gatewaywebhook.ExecutionRef{}, err
	}
	summary, err := a.store.Run(ctx, binding.RunID)
	if err != nil {
		_ = a.store.DeleteCorrelation(ctx, delivery.Source, delivery.EventType, delivery.ExternalID, delivery.DedupeKey)
		return true, gatewaywebhook.ExecutionRef{}, err
	}
	if err := a.runtime.Signal(ctx, durable.RunRef{Key: summary.DurableKey}, binding.SignalName, normalized.Payload); err != nil {
		_ = a.store.DeleteCorrelation(ctx, delivery.Source, delivery.EventType, delivery.ExternalID, delivery.DedupeKey)
		return true, gatewaywebhook.ExecutionRef{}, fmt.Errorf("signal run %s: %w", binding.RunID, err)
	}
	return true, gatewaywebhook.ExecutionRef{ExecutionID: binding.RunID}, nil
}
