package appchannel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	CommandChannel              = "app"
	maxConcurrentAsyncCommands  = 8
	maxAsyncCommandDuration     = 15 * time.Minute
	commandIdempotencyKeyPrefix = "app:command:"
	responseKindTurn            = "turn"
	responseKindCommand         = "command"
	responseKindCommandAsync    = "command_async"
	responseKindOperationAsync  = "operation_async"
	frameCommandProgress        = "command.progress"
	frameCommandResult          = "command.result"
)

func CommandBinding() command.Binding {
	return command.Binding{
		Channel: CommandChannel,
		Style:   command.StyleMessenger,
		Names:   []string{"help", "status", "session", "new", "cancel", "skill", "fast", "deep", "effort"},
	}
}

type OperationProjection interface {
	Catalog() []operation.ChatGroup
	Operation(id string) (*operation.Descriptor, error)
	Preview(ctx context.Context, caller *operation.Caller, id string, input json.RawMessage) (operation.ChatPreview, error)
	Confirm(ctx context.Context, caller *operation.Caller, id string, input json.RawMessage, previewDigest string) (operation.ChatPreview, error)
	Execute(ctx context.Context, exec *operation.ChatExecution) (operation.ChatResult, error)
}

type commandResponse struct {
	Kind                 string          `json:"kind"`
	CommandID            string          `json:"command_id"`
	IntentID             string          `json:"intent_id,omitempty"`
	SessionID            string          `json:"session_id"`
	Command              string          `json:"command"`
	OperationID          string          `json:"operation_id,omitempty"`
	Lines                []string        `json:"lines"`
	Code                 string          `json:"code,omitempty"`
	Diagnostic           bool            `json:"diagnostic"`
	SwitchSessionID      string          `json:"switch_session_id,omitempty"`
	ConfirmationRequired bool            `json:"confirmation_required,omitempty"`
	UnlockRequired       bool            `json:"unlock_required,omitempty"`
	RequestDigest        string          `json:"request_digest,omitempty"`
	PreviewDigest        string          `json:"preview_digest,omitempty"`
	OperationInput       json.RawMessage `json:"operation_input,omitempty"`
	UntrustedOutput      bool            `json:"untrusted_output,omitempty"`
	Data                 json.RawMessage `json:"data,omitempty"`
}

type commandProgress struct {
	CommandID   string `json:"command_id"`
	SessionID   string `json:"session_id"`
	Command     string `json:"command"`
	OperationID string `json:"operation_id,omitempty"`
	Message     string `json:"message"`
}

type asyncCommands struct {
	slots    chan struct{}
	mu       sync.RWMutex
	stopping bool
	stop     chan struct{}
	wg       sync.WaitGroup
}

func newAsyncCommands() *asyncCommands {
	return &asyncCommands{slots: make(chan struct{}, maxConcurrentAsyncCommands), stop: make(chan struct{})}
}

func (a *asyncCommands) spawn(callCtx context.Context, fn func(ctx context.Context)) bool {
	select {
	case a.slots <- struct{}{}:
	default:
		return false
	}
	a.mu.RLock()
	if a.stopping {
		a.mu.RUnlock()
		<-a.slots
		return false
	}
	a.wg.Add(1)
	a.mu.RUnlock()
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(callCtx), maxAsyncCommandDuration)
	stop := a.stop
	go func() {
		defer a.wg.Done()
		defer func() { <-a.slots }()
		defer cancel()
		watchDone := make(chan struct{})
		defer close(watchDone)
		go func() {
			select {
			case <-stop:
				cancel()
			case <-watchDone:
			}
		}()
		fn(runCtx)
	}()
	return true
}

func (a *asyncCommands) drain(ctx context.Context) {
	a.mu.Lock()
	if !a.stopping {
		a.stopping = true
		close(a.stop)
	}
	a.mu.Unlock()
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (h *Handler) DrainCommands(ctx context.Context) {
	if h == nil || h.async == nil {
		return
	}
	h.async.drain(ctx)
}

func (h *Handler) slashInvocation(body *sendMessagePayload) (command.Invocation, bool) {
	if h.commands == nil || body == nil || body.About != nil || len(body.AttachmentIDs) > 0 || strings.TrimSpace(body.Skill) != "" {
		return command.Invocation{}, false
	}
	inv, ok := command.Parse(strings.TrimSpace(body.Text))
	if !ok || !h.commands.Registry().Recognized(CommandChannel, inv.Name) {
		return command.Invocation{}, false
	}
	return inv, true
}

func commandID(idempotencyHeader, deviceID string) (string, error) {
	if key := strings.TrimSpace(idempotencyHeader); key != "" {
		sum := sha256.Sum256([]byte(deviceID + "\x00" + key))
		return "cmd_" + hex.EncodeToString(sum[:12]), nil
	}
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "cmd_" + hex.EncodeToString(raw[:]), nil
}

func (h *Handler) handleSlashCommand(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string, inv *command.Invocation, body *sendMessagePayload) {
	ctx := r.Context()
	if h.commandEffects == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "chat commands are unavailable")
		return
	}
	tierHint, validTier := runtimeingress.ParseTierHint(body.TierHint)
	if !validTier {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid tier_hint")
		return
	}
	effortHint, validEffort := runtimeingress.ParseEffortLevel(body.EffortHint)
	if !validEffort {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid effort_hint")
		return
	}
	requestedProjectID := strings.TrimSpace(body.ProjectID)
	if requestedProjectID != "" {
		if len(requestedProjectID) > workspace.MaxProjectIDLen {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "project_id exceeds 64 characters")
			return
		}
		if preErr := h.preflightProjectForTurn(ctx, dev, requestedProjectID); preErr != nil {
			writeFaultError(w, preErr)
			return
		}
	}
	sess, boundProject, err := h.ensureOwnerAppSessionWithProject(ctx, sessionID, dev.OwnerID, requestedProjectID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if boundProject && h.hub != nil {
		h.publishSessionProjectUpdate(ctx, dev.OwnerID, &sess)
	}
	id, err := commandID(r.Header.Get("Idempotency-Key"), dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	caller := &command.Caller{
		Channel:         CommandChannel,
		PrincipalID:     dev.OwnerID,
		Class:           principal.ClassOwner,
		ConversationKey: sess.ID,
		SessionID:       sess.ID,
		AgentID:         sess.AgentID,
		Direct:          true,
	}
	base := commandResponse{Kind: responseKindCommand, CommandID: id, SessionID: sess.ID, Command: inv.Name, Lines: []string{}}
	if preview, previewed := h.previewConfirmedOperation(ctx, caller, inv, &base); previewed {
		h.publishCommandFrame(dev.OwnerID, sess.ID, frameCommandResult, preview)
		writeJSON(w, http.StatusOK, preview)
		return
	}
	run := &chatcommand.Run{
		Effects:        h.commandEffects,
		Dispatcher:     h.commands,
		Logger:         h.logger,
		Caller:         caller,
		Invocation:     inv,
		IdempotencyKey: commandIdempotencyKeyPrefix + id,
		EffectSession:  sess.ID,
	}
	if chatcommand.IsLongRunning(h.commands, caller, inv) {
		h.startAsyncCommand(w, r, dev, run, &base)
		return
	}
	outcome, err := chatcommand.Execute(ctx, run)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	resp := commandResult(&base, &outcome)
	if receipt := outcome.Receipt; receipt != nil && (receipt.Turn || receipt.Skill != nil || receipt.TierHint != "" || receipt.EffortHint != "") {
		if receipt.TierHint != "" {
			tierHint = receipt.TierHint
		}
		if receipt.EffortHint != "" {
			effortHint = receipt.EffortHint
		}
		h.submitCommandTurn(w, r, dev, sess.ID, &turnOverrides{skill: receipt.Skill, tierHint: tierHint, effortHint: effortHint, text: receipt.TurnText})
		return
	}
	h.publishCommandFrame(dev.OwnerID, sess.ID, frameCommandResult, resp)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) previewConfirmedOperation(ctx context.Context, caller *command.Caller, inv *command.Invocation, base *commandResponse) (commandResponse, bool) {
	if h.operations == nil {
		return commandResponse{}, false
	}
	ref, ok := h.commands.Operation(caller, inv)
	if !ok {
		return commandResponse{}, false
	}
	descriptor, err := h.operations.Operation(ref.ID)
	if err != nil || (!descriptor.RequiresOwnerUnlock() && !descriptor.AppliesAfterPreview()) {
		return commandResponse{}, false
	}
	resp := *base
	resp.OperationID = ref.ID
	resp.UnlockRequired = descriptor.RequiresOwnerUnlock()
	preview, err := h.operations.Preview(ctx, operationCaller(caller), ref.ID, ref.Input)
	if err != nil {
		resp.Diagnostic = true
		resp.Code = operationErrorCode(err)
		resp.Lines = []string{operationErrorText(err)}
		return resp, true
	}
	resp.Lines = preview.Lines
	resp.ConfirmationRequired = true
	resp.RequestDigest = preview.RequestDigest
	resp.PreviewDigest = preview.PreviewDigest
	resp.OperationInput = preview.Input
	return resp, true
}

func operationCaller(caller *command.Caller) *operation.Caller {
	return &operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: caller.PrincipalID,
		Class:       caller.Class,
		SessionID:   caller.SessionID,
		AgentID:     caller.AgentID,
		Channel:     caller.Channel,
		Direct:      true,
	}
}

func commandResult(base *commandResponse, outcome *chatcommand.Outcome) commandResponse {
	resp := *base
	resp.IntentID = outcome.IntentID
	receipt := outcome.Receipt
	if receipt == nil {
		return resp
	}
	if receipt.Lines != nil {
		resp.Lines = receipt.Lines
	}
	resp.Code = receipt.Code
	resp.Diagnostic = receipt.Diagnostic
	resp.OperationID = receipt.OperationID
	resp.SwitchSessionID = receipt.SwitchSessionID
	resp.Data = receipt.Data
	return resp
}

func (h *Handler) startAsyncCommand(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, run *chatcommand.Run, base *commandResponse) {
	accepted := *base
	accepted.Kind = responseKindCommandAsync
	if ref, ok := h.commands.Operation(run.Caller, run.Invocation); ok {
		accepted.OperationID = ref.ID
	}
	ownerID := dev.OwnerID
	runCopy := *run
	callerCopy := *run.Caller
	invCopy := *run.Invocation
	runCopy.Caller, runCopy.Invocation = &callerCopy, &invCopy
	progress := commandProgress{CommandID: accepted.CommandID, SessionID: accepted.SessionID, Command: accepted.Command, OperationID: accepted.OperationID}
	runCopy.OnProgress = func(message string) {
		update := progress
		update.Message = message
		h.publishCommandFrame(ownerID, update.SessionID, frameCommandProgress, update)
	}
	started := h.async.spawn(r.Context(), func(ctx context.Context) {
		outcome, err := chatcommand.Execute(ctx, &runCopy)
		final := commandResult(&accepted, &outcome)
		final.Kind = responseKindCommand
		if err != nil {
			h.logger.WarnContext(ctx, "async app command failed", "component", "app", "session_id", accepted.SessionID, "error", err)
			final.Diagnostic = true
			final.Code = string(command.ErrorCodeFailed)
			final.Lines = []string{"The command could not finish."}
		}
		h.publishCommandFrame(ownerID, accepted.SessionID, frameCommandResult, final)
	})
	if !started {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "too many commands are running")
		return
	}
	writeJSON(w, http.StatusAccepted, accepted)
}

func (h *Handler) publishCommandFrame(ownerID, sessionID, frameType string, payload any) {
	if h.hub == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{Stream: turn.HubStreamChat, Type: frameType, SessionID: sessionID, Payload: raw})
}

func (h *Handler) submitCommandTurn(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID string, overrides *turnOverrides) {
	submitted, resolved, err := h.submitAppMessage(r.Context(), dev, sessionID, r.Header.Get("Idempotency-Key"), &sendMessagePayload{Text: overrides.text}, overrides)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeTurnAccepted(w, &submitted, resolved, overrides)
}

type catalogCommand struct {
	Name         string `json:"name"`
	Usage        string `json:"usage,omitempty"`
	Summary      string `json:"summary"`
	TurnStarting bool   `json:"turn_starting"`
}

type commandCatalog struct {
	Commands []catalogCommand      `json:"commands"`
	Groups   []operation.ChatGroup `json:"groups"`
}

func (h *Handler) commandCatalog() commandCatalog {
	catalog := commandCatalog{Commands: []catalogCommand{}, Groups: []operation.ChatGroup{}}
	if h.commands == nil {
		return catalog
	}
	registry := h.commands.Registry()
	defs := registry.Definitions(CommandChannel)
	for i := range defs {
		def := &defs[i]
		if def.Kind == command.KindOperation || def.Kind == command.KindTerminalOnly || def.Audience == command.AudienceGuests {
			continue
		}
		catalog.Commands = append(catalog.Commands, catalogCommand{Name: def.Name, Usage: def.Usage, Summary: def.Summary, TurnStarting: def.Kind == command.KindTurn})
	}
	if h.operations == nil {
		return catalog
	}
	for _, group := range h.operations.Catalog() {
		if registry.Bound(CommandChannel, group.Name) {
			catalog.Groups = append(catalog.Groups, group)
		}
	}
	return catalog
}

func (h *Handler) handleCommandCatalog(w http.ResponseWriter, r *http.Request) {
	raw, err := json.Marshal(h.commandCatalog())
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "command catalog is unavailable")
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"sha256:` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", etag)
	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func matchesETag(header, etag string) bool {
	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(candidate), "W/"))
		if candidate == etag || candidate == "*" {
			return true
		}
	}
	return false
}

func operationErrorCode(err error) string {
	if code, ok := fault.CodeOf[operation.ErrorCode](err); ok {
		return string(code)
	}
	return string(operation.ErrorCodeFailed)
}

func operationErrorText(err error) string {
	return operation.SafeText(err)
}
