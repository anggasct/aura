package operation

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
)

type ChatParam struct {
	Name     string          `json:"name"`
	Flag     string          `json:"flag,omitempty"`
	Kind     ParamKind       `json:"kind"`
	Summary  string          `json:"summary,omitempty"`
	Required bool            `json:"required"`
	Position int             `json:"position,omitempty"`
	Rest     bool            `json:"rest,omitempty"`
	Enum     []string        `json:"enum,omitempty"`
	Default  json.RawMessage `json:"default,omitempty"`
	Prompt   string          `json:"prompt,omitempty"`
}

type ChatOperation struct {
	ID              string            `json:"id"`
	Verb            string            `json:"verb"`
	Command         string            `json:"command"`
	Usage           string            `json:"usage"`
	Summary         string            `json:"summary"`
	Risk            Risk              `json:"risk"`
	FreshApproval   bool              `json:"fresh_approval"`
	UnlockRequired  bool              `json:"unlock_required"`
	Confirmation    OwnerConfirmation `json:"confirmation,omitempty"`
	Preview         bool              `json:"preview"`
	LongRunning     bool              `json:"long_running"`
	UntrustedOutput bool              `json:"untrusted_output"`
	Params          []ChatParam       `json:"params"`
}

type ChatGroup struct {
	Name       string          `json:"name"`
	Summary    string          `json:"summary"`
	Operations []ChatOperation `json:"operations"`
}

type ChatPreview struct {
	OperationID    string
	Input          json.RawMessage
	RequestDigest  string
	PreviewDigest  string
	Lines          []string
	Empty          bool
	Direct         bool
	UnlockRequired bool
	code           string
	rawDigest      string
}

type ChatExecution struct {
	Caller         Caller
	OperationID    string
	Input          json.RawMessage
	IdempotencyKey string
	Confirmed      *ChatPreview
}

type ChatResult struct {
	OperationID     string
	Data            json.RawMessage
	Lines           []string
	UntrustedOutput bool
	RequestDigest   string
	Performed       bool
}

func SafeText(err error) string {
	return safeText(err)
}

func (d *Descriptor) RequiresOwnerUnlock() bool {
	return d != nil && (d.FreshApproval || d.Risk == RiskTrustGrant || d.Risk == RiskDestructive)
}

func (d *Descriptor) AppliesAfterPreview() bool {
	return d != nil && d.appliesAfterPreview()
}

func (d *Descriptor) needsConfirmedPreview() bool {
	return d.appliesAfterPreview() || d.RequiresOwnerUnlock()
}

func (c *Chat) Catalog() []ChatGroup {
	if c == nil || c.registry == nil {
		return nil
	}
	var groups []ChatGroup
	for _, group := range c.registry.groups {
		var operations []ChatOperation
		for _, member := range c.members(group.Name) {
			descriptor := member.descriptor
			if !descriptor.Projects(SurfaceChat) {
				continue
			}
			operations = append(operations, chatOperation(group.Name, descriptor))
		}
		if len(operations) == 0 {
			continue
		}
		slices.SortFunc(operations, func(a, b ChatOperation) int { return strings.Compare(a.ID, b.ID) })
		groups = append(groups, ChatGroup{Name: group.Name, Summary: group.Summary, Operations: operations})
	}
	return groups
}

func chatOperation(group string, descriptor *Descriptor) ChatOperation {
	params := make([]ChatParam, 0, len(descriptor.Params))
	for _, param := range descriptor.paramsOn(SurfaceChat) {
		flag := flagOf(param, SurfaceChat)
		projected := ChatParam{
			Name:     param.Name,
			Kind:     param.Kind,
			Summary:  flag.Summary,
			Required: param.Required,
			Position: param.Position,
			Rest:     param.Rest,
			Enum:     flag.Values,
			Prompt:   param.Prompt,
		}
		if param.Position == 0 {
			projected.Flag = flagPrefix + flag.Name
		}
		if !param.Secret {
			projected.Default = slices.Clone(param.Default)
		}
		params = append(params, projected)
	}
	verb := strings.Join(verbPath(group, descriptor.ID), " ")
	return ChatOperation{
		ID:              descriptor.ID,
		Verb:            verb,
		Command:         strings.TrimSpace("/" + group + " " + verb),
		Usage:           synopsis(descriptor, SurfaceChat),
		Summary:         descriptor.Summary,
		Risk:            descriptor.Risk,
		FreshApproval:   descriptor.FreshApproval,
		UnlockRequired:  descriptor.RequiresOwnerUnlock(),
		Confirmation:    descriptor.OwnerConfirmation(),
		Preview:         descriptor.appliesAfterPreview(),
		LongRunning:     descriptor.LongRunning,
		UntrustedOutput: descriptor.UntrustedOutput || descriptor.ResultTaint != nil,
		Params:          params,
	}
}

func (c *Chat) Operation(id string) (*Descriptor, error) {
	if c == nil || c.registry == nil {
		return nil, nilArgument("chat projection")
	}
	found, ok := c.registry.entries[id]
	if !ok {
		return nil, NewError(ErrorCodeUnknown, "operation: no such operation")
	}
	if !found.descriptor.Projects(SurfaceChat) || !capabilitiesMet(found.descriptor, c.capabilities) {
		return nil, NewError(ErrorCodeNotExposed, "operation: the operation is not available in chat")
	}
	copied := found.descriptor.clone()
	return &copied, nil
}

func (c *Chat) Preview(ctx context.Context, caller *Caller, id string, input json.RawMessage) (ChatPreview, error) {
	descriptor, err := c.Operation(id)
	if err != nil {
		return ChatPreview{}, err
	}
	if caller == nil || caller.Surface != SurfaceChat {
		return ChatPreview{}, NewError(ErrorCodeInvalidArgument, "operation: a typed chat preview needs a chat caller")
	}
	canonical, err := descriptor.Validate(SurfaceChat, normalizedInput(input))
	if err != nil {
		return ChatPreview{}, err
	}
	preview := ChatPreview{
		OperationID:    id,
		Input:          canonical,
		RequestDigest:  Digest(canonical),
		UnlockRequired: descriptor.RequiresOwnerUnlock(),
	}
	if !descriptor.appliesAfterPreview() && !c.registry.HasLivePreview(id) {
		preview.PreviewDigest = preview.RequestDigest
		preview.Lines, err = synthesizedPreviewLines(descriptor, canonical)
		return preview, err
	}
	live, err := c.registry.Preview(ctx, id, &Call{Caller: *caller, Input: canonical})
	if err != nil {
		return ChatPreview{}, err
	}
	preview.Lines = previewLines(&live)
	preview.rawDigest = live.Digest
	preview.PreviewDigest = Digest(json.RawMessage(id + "\x00" + live.Digest + "\x00" + strings.Join(preview.Lines, "\n")))
	preview.Empty = live.Empty
	preview.Direct = live.Direct
	preview.code = live.Code
	return preview, nil
}

func normalizedInput(input json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(input)) == 0 {
		return json.RawMessage(`{}`)
	}
	return input
}

func synthesizedPreviewLines(descriptor *Descriptor, canonical json.RawMessage) ([]string, error) {
	var buffer bytes.Buffer
	if err := renderRecord(&buffer, decodedObject(canonical), nil, true); err != nil {
		return nil, wrapError(ErrorCodeFailed, "the preview cannot be rendered", err)
	}
	lines := []string{displayText(descriptor.Summary, true)}
	if text := strings.TrimSuffix(buffer.String(), "\n"); text != "" {
		lines = append(lines, strings.Split(text, "\n")...)
	}
	return lines, nil
}

func decodedObject(raw json.RawMessage) map[string]json.RawMessage {
	object := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &object); err != nil {
		return map[string]json.RawMessage{}
	}
	return object
}

func (c *Chat) Confirm(ctx context.Context, caller *Caller, id string, input json.RawMessage, previewDigest string) (ChatPreview, error) {
	descriptor, err := c.Operation(id)
	if err != nil {
		return ChatPreview{}, err
	}
	fresh, err := c.Preview(ctx, caller, id, input)
	if err != nil {
		return ChatPreview{}, err
	}
	if !descriptor.needsConfirmedPreview() {
		return fresh, nil
	}
	if strings.TrimSpace(previewDigest) == "" || previewDigest != fresh.PreviewDigest {
		return fresh, NewError(ErrorCodePreviewStale, "the preview changed; review it again")
	}
	return fresh, nil
}

func (c *Chat) Execute(ctx context.Context, exec *ChatExecution) (ChatResult, error) {
	if exec == nil {
		return ChatResult{}, nilArgument("chat execution")
	}
	descriptor, err := c.Operation(exec.OperationID)
	if err != nil {
		return ChatResult{}, err
	}
	if exec.Caller.Surface != SurfaceChat {
		return ChatResult{}, NewError(ErrorCodeInvalidArgument, "operation: a typed chat execution needs a chat caller")
	}
	confirmed := exec.Confirmed
	if descriptor.needsConfirmedPreview() && confirmed == nil {
		return ChatResult{}, NewError(ErrorCodeConfirmation, "the operation needs a confirmed preview")
	}
	input := normalizedInput(exec.Input)
	if confirmed != nil {
		input = confirmed.Input
	}
	call := &Call{
		Caller:         exec.Caller,
		Input:          slices.Clone(input),
		IdempotencyKey: exec.IdempotencyKey,
	}
	canonical, err := descriptor.Validate(SurfaceChat, call.Input)
	if err != nil {
		return ChatResult{}, err
	}
	call.RequestDigest = Digest(canonical)
	if confirmed != nil && (descriptor.appliesAfterPreview() || c.registry.HasLivePreview(descriptor.ID)) {
		if confirmed.Empty && !confirmed.Direct {
			return ChatResult{OperationID: descriptor.ID, Data: json.RawMessage(`{}`), Lines: slices.Clone(confirmed.Lines), RequestDigest: call.RequestDigest}, nil
		}
		call.PreviewDigest = confirmed.rawDigest
		call.Confirmation = confirmed.code
	}
	result, err := c.registry.Invoke(ctx, descriptor.ID, call)
	if err != nil {
		return ChatResult{}, err
	}
	lines, err := descriptor.renderedLines(SurfaceChat, result.Data)
	if err != nil {
		return ChatResult{}, err
	}
	return ChatResult{
		OperationID:     descriptor.ID,
		Data:            result.Data,
		Lines:           lines,
		UntrustedOutput: descriptor.UntrustedOutput || (descriptor.ResultTaint != nil && descriptor.ResultTaint(result.Data)),
		RequestDigest:   call.RequestDigest,
		Performed:       true,
	}, nil
}
