package email

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	SendToolName    = "email_send"
	MaxSubjectBytes = 160
	MaxBodyBytes    = 65536
)

type outbox interface {
	RouteOf(sessionID string) (Route, bool)
	Send(ctx context.Context, outgoing *Outgoing) (string, error)
	AccountInfo(name string) (AccountInfo, bool)
	SendFromAccount(ctx context.Context, account string, outgoing *Outgoing) (string, error)
}

type sendArguments struct {
	Account string `json:"account,omitempty"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func SendToolDefinition() tools.Definition {
	return tools.Definition{
		Name:             SendToolName,
		Version:          tools.Version,
		Description:      "Send an outbound email with recipient, subject, and body via a configured email account.",
		Channel:          principal.ChannelEmail,
		Schema:           []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/email_send/v1","type":"object","properties":{"account":{"type":"string","minLength":1,"maxLength":64},"to":{"type":"string","minLength":3,"maxLength":254},"subject":{"type":"string","minLength":1,"maxLength":160},"body":{"type":"string","minLength":1,"maxLength":65536}},"required":["to","subject","body"],"additionalProperties":false}`),
		RequiresApproval: true,
		Effectful:        true,
		OptIn:            true,
		ExternalSink:     true,
		ExactDisplay:     true,
		SafetyGroup:      tools.SafetyGroupMessaging,
		Display:          []string{"to", "account", "subject", "body"},
		Validator:        validateSendArguments,
		EffectMetadata:   sendEffectMetadata,
	}
}

func sendEffectMetadata(sessionID, idemKey string, arguments json.RawMessage) (map[string]string, error) {
	var args sendArguments
	if err := json.Unmarshal(arguments, &args); err != nil {
		return nil, err
	}
	to := normalizeEmailAddress(args.To)
	if to == "" {
		return nil, errors.New("recipient email must not be empty")
	}
	meta := map[string]string{
		"recipient_email": to,
	}
	body := cleanBody(args.Body)
	if sessionID != "" && idemKey != "" && body != "" {
		base := freshKeyPrefix + idemKey
		op := sendOperation{
			To:      to,
			Subject: freshSubject(args.Subject),
			Body:    body,
		}
		meta["inner_idempotency_key"] = idempotencyKey(base, sessionID, "|"+op.To+"|"+op.Subject, &op)
	}
	return meta, nil
}

type workflowSendSchema struct {
	Schema               string                    `json:"$schema"`
	ID                   string                    `json:"$id"`
	Type                 string                    `json:"type"`
	Properties           map[string]map[string]any `json:"properties"`
	Required             []string                  `json:"required"`
	AdditionalProperties bool                      `json:"additionalProperties"`
}

func WorkflowSendToolDefinition(accounts []Account) tools.Definition {
	definition := SendToolDefinition()
	byName := make(map[string]Account, len(accounts))
	names := make([]string, 0, len(accounts))
	for i := range accounts {
		account := accounts[i]
		byName[account.Name] = account
		names = append(names, account.Name)
	}
	slices.Sort(names)
	if len(names) > 0 {
		var doc workflowSendSchema
		if err := json.Unmarshal(definition.Schema, &doc); err == nil {
			doc.Properties["account"] = map[string]any{"type": "string", "enum": names}
			doc.Required = []string{"account", "to", "subject", "body"}
			if encoded, err := json.Marshal(doc); err == nil {
				definition.Schema = encoded
			}
		}
	}
	definition.Validator = func(raw json.RawMessage) (json.RawMessage, error) {
		normalized, err := validateSendArguments(raw)
		if err != nil {
			return nil, err
		}
		var args sendArguments
		if err := json.Unmarshal(normalized, &args); err != nil {
			return nil, err
		}
		if args.Account == "" {
			return nil, errors.New(`argument "account" is required for workflow email_send steps`)
		}
		matched, ok := byName[args.Account]
		if !ok {
			return nil, errors.New("email account is not configured")
		}
		if normalizeEmailAddress(args.To) == normalizeEmailAddress(matched.Address) {
			return nil, errors.New("recipient cannot be the sending account's own address")
		}
		return normalized, nil
	}
	return definition
}

func normalizeEmailAddress(address string) string {
	return strings.ToLower(strings.TrimSpace(address))
}

func SendToolRule() approval.Rule {
	definition := SendToolDefinition()
	return toolbroker.DefaultRule(&definition)
}

func validateSendArguments(raw json.RawMessage) (json.RawMessage, error) {
	value, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, err
	}
	if err := tools.RejectUnknown(value, "to", "account", "subject", "body"); err != nil {
		return nil, err
	}
	if _, hasAccount := value["account"]; hasAccount {
		if err := tools.ValidateString(value, "account"); err != nil {
			return nil, err
		}
		account, _ := value["account"].(string)
		if err := configkit.ValidateAccountName("account", account); err != nil {
			return nil, err
		}
	}
	for _, key := range []string{"to", "subject", "body"} {
		if err := tools.ValidateString(value, key); err != nil {
			return nil, err
		}
	}
	rawTo, _ := value["to"].(string)
	subject, _ := value["subject"].(string)
	body, _ := value["body"].(string)
	to := normalizeEmailAddress(rawTo)
	if !principal.IsPlainEmailAddress(to) {
		return nil, fmt.Errorf("argument %q must be exactly one plain email address", "to")
	}
	value["to"] = to
	if len(subject) > MaxSubjectBytes {
		return nil, fmt.Errorf("argument %q must be at most %d bytes", "subject", MaxSubjectBytes)
	}
	if len(body) > MaxBodyBytes {
		return nil, fmt.Errorf("argument %q must be at most %d bytes", "body", MaxBodyBytes)
	}
	return json.Marshal(value)
}

type sendToolProvider struct {
	outbox outbox
}

func NewToolProvider(adapters ...*Adapter) toolbroker.ToolProvider {
	return newToolProvider(NewOutbox(adapters))
}

func newToolProvider(outbox outbox) *sendToolProvider {
	return &sendToolProvider{outbox: outbox}
}

func (p *sendToolProvider) Tools() []toolbroker.ToolRegistration {
	return []toolbroker.ToolRegistration{{
		Definition:    SendToolDefinition(),
		Adapter:       p.adapter,
		Rule:          SendToolRule(),
		ApprovalGuard: p.guard,
	}}
}

func (p *sendToolProvider) route(sessionID string) (Route, bool) {
	if p == nil || p.outbox == nil {
		return Route{}, false
	}
	route, ok := p.outbox.RouteOf(sessionID)
	return route, ok && route.Account != "" && route.Sender != ""
}

func (p *sendToolProvider) accountInfo(account string) (AccountInfo, bool) {
	if p == nil || p.outbox == nil || account == "" {
		return AccountInfo{}, false
	}
	info, ok := p.outbox.AccountInfo(account)
	return info, ok && info.Name != ""
}

func (p *sendToolProvider) guard(_ context.Context, request *toolbroker.ToolRequest) (bool, error) {
	if request == nil {
		return true, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	if request.PrincipalClass == principal.ClassPublic {
		return true, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "email_send is not available to public principals")
	}
	var args sendArguments
	if err := json.Unmarshal(request.Arguments, &args); err != nil {
		return true, err
	}
	if request.Origin == turn.OriginWorkflow {
		if args.Account == "" {
			return true, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "workflow email_send requires an explicit account")
		}
		info, ok := p.accountInfo(args.Account)
		if !ok {
			return true, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "email account is not configured")
		}
		if request.PrincipalClass == principal.ClassTrusted && info.Persona != request.AgentID {
			return true, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "trusted workflow cannot send from another persona's email account")
		}
		if normalizeEmailAddress(args.To) == normalizeEmailAddress(info.Address) {
			return true, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "recipient cannot be the sending account's own address")
		}
		return true, nil
	}
	route, ok := p.route(request.SessionID)
	if args.Account != "" && (!ok || args.Account != route.Account) {
		return true, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "email_send on an email turn cannot send from another account")
	}
	return !ok || args.To != route.Sender, nil
}

func (p *sendToolProvider) adapter(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	if request.PrincipalClass == principal.ClassPublic {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "email_send is not available to public principals")
	}
	var args sendArguments
	if err := json.Unmarshal(request.Arguments, &args); err != nil || !principal.IsPlainEmailAddress(normalizeEmailAddress(args.To)) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "to must be one plain email address")
	}
	args.To = normalizeEmailAddress(args.To)
	if request.Origin == turn.OriginWorkflow {
		if args.Account == "" {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "workflow email_send requires an explicit account")
		}
		info, ok := p.accountInfo(args.Account)
		if !ok {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "email account is not configured")
		}
		if request.PrincipalClass == principal.ClassTrusted && info.Persona != request.AgentID {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "trusted workflow cannot send from another persona's email account")
		}
		if args.To == normalizeEmailAddress(info.Address) {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "recipient cannot be the sending account's own address")
		}
		messageID, err := p.outbox.SendFromAccount(ctx, args.Account, &Outgoing{
			SessionID:      request.SessionID,
			IdempotencyKey: request.IdempotencyKey,
			To:             args.To,
			Subject:        args.Subject,
			Body:           args.Body,
		})
		if err != nil {
			return toolbroker.ToolResult{}, mapSendError(ctx, err)
		}
		encoded, err := json.Marshal(map[string]string{"status": "sent", "account": info.Name, "message_id": messageID})
		if err != nil {
			return toolbroker.ToolResult{}, err
		}
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
	}
	route, ok := p.route(request.SessionID)
	if !ok {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "this session has no email account to send from")
	}
	if args.Account != "" && args.Account != route.Account {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "email_send on an email turn cannot send from another account")
	}
	messageID, err := p.outbox.Send(ctx, &Outgoing{
		SessionID:      request.SessionID,
		IdempotencyKey: request.IdempotencyKey,
		To:             args.To,
		Subject:        args.Subject,
		Body:           args.Body,
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapSendError(ctx, err)
	}
	encoded, err := json.Marshal(map[string]string{"status": "sent", "account": route.Account, "message_id": messageID})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
}

func mapSendError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, coded := fault.CodeOf[toolbroker.ResultClass](err); coded {
		return err
	}
	if errors.Is(err, ErrNoRoute) {
		return toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "this session has no email account to send from")
	}
	switch code, _ := fault.CodeOf[ErrorCode](err); code {
	case ErrorCodeMessageInvalid, ErrorCodeInvalidArgument:
		return toolbroker.Errorf(toolbroker.ResultInvalidArgument, "the message cannot be sent as written")
	case ErrorCodeDeliveryAmbiguous:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "the delivery outcome is unknown and the message was not resent")
	default:
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "email could not be sent")
	}
}
