package email

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/media"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type replyReference struct {
	MessageID  string                  `json:"message_id"`
	Sender     string                  `json:"sender"`
	Subject    string                  `json:"subject"`
	References []string                `json:"references,omitempty"`
	Artifacts  []media.ArtifactSummary `json:"artifacts,omitempty"`
}

const attachmentOnlyText = "[attachment]"

type admission struct {
	messageID    string
	subject      string
	principal    string
	displayName  string
	class        principal.Class
	persona      string
	botVersionID string
	session      string
	ownerPreview bool
	reply        json.RawMessage
}

func (a *Adapter) ingest(ctx context.Context, session Session, info MessageInfo) error {
	if info.Size > a.cfg.MaxAttachmentBytes+messageOverhead {
		a.drop(ctx, info.UID, dropMessageTooLarge, true)
		return nil
	}
	raw, err := session.Header(ctx, info.UID, maxHeaderBytes)
	if err != nil {
		return a.fetchFailure(ctx, info.UID, err)
	}
	if len(raw) > maxHeaderBytes {
		a.drop(ctx, info.UID, dropMessageTooLarge, true)
		return nil
	}
	header, ok := readHeader(raw)
	if !ok {
		a.drop(ctx, info.UID, dropMessageMalformed, false)
		return nil
	}
	if isAutomated(header) {
		a.drop(ctx, info.UID, dropAutomatedMail, false)
		return nil
	}
	sender, ok := senderOf(header)
	if !ok {
		a.drop(ctx, info.UID, dropSenderInvalid, false)
		return nil
	}
	if sender == a.account.Address {
		a.drop(ctx, info.UID, dropAutomatedMail, false)
		return nil
	}
	messageID, ok := messageIDOf(header)
	if !ok {
		a.drop(ctx, info.UID, dropSenderInvalid, false)
		return nil
	}
	if !authenticatedSender(&header.Header.Header, a.account.AuthservID, domainOf(sender)) {
		a.drop(ctx, info.UID, dropSenderUnauthenticated, true)
		return nil
	}
	found := admission{messageID: messageID, subject: subjectOf(header), displayName: principal.SanitizeDisplayName(sender)}
	if reason := a.admit(ctx, sender, &found); reason != "" {
		a.drop(ctx, info.UID, reason, true)
		return nil
	}
	root := threadRoot(header, messageID)
	if found.ownerPreview {
		root = "preview:" + root
	}
	sessionID, err := a.threadSession(ctx, found.persona, root, found.principal)
	if err != nil {
		return fault.Wrap(ErrorCodeIntakeFailed, "thread session is not resolvable", err)
	}
	found.session = sessionID
	reply, err := json.Marshal(replyReference{MessageID: messageID, Sender: sender, Subject: found.subject, References: referenceIDs(header)})
	if err != nil {
		return fault.Wrap(ErrorCodeIntakeFailed, "reply reference is not encodable", err)
	}
	found.reply = reply
	return a.deliverToRuntime(ctx, session, info, &found)
}

func (a *Adapter) fetchFailure(ctx context.Context, uid uint32, err error) error {
	if fault.HasCode(err, ErrorCodeMessageUnavailable) {
		a.drop(ctx, uid, dropMessageUnavailable, false)
		return nil
	}
	return err
}

func (a *Adapter) admit(ctx context.Context, sender string, found *admission) dropReason {
	allowlisted := slices.Contains(a.account.AllowedSenders, sender)
	principalID, class, known := a.owners.Resolve(principal.ChannelEmail, sender, allowlisted, a.servesPublic())
	if !known {
		if persona, routed := a.routePersona(sender); routed {
			if a.isBlockedOnBot(ctx, persona, principal.Namespaced(principal.ChannelEmail, sender)) {
				return dropBlocked
			}
		}
		return dropAuthorNotAllowed
	}
	persona, routed := a.routePersona(sender)
	if !routed {
		return dropPersonaUnrouted
	}
	definition, defined := a.personaDefinition(persona)
	if !defined {
		return dropAudience
	}
	if class == principal.ClassOwner && definition.OwnerAsVisitor() {
		principalID = principal.BotOwnerPreviewID(persona)
		class = access.VisitorPreviewClass(&definition)
		found.ownerPreview = true
	}
	var botVersionID string
	if class != principal.ClassOwner {
		if a.isBlockedOnBot(ctx, persona, principalID) {
			return dropBlocked
		}
		serving, verID, ok, fromServing, sErr := a.servingPersonaDefinition(ctx, persona, class)
		if sErr != nil || !ok {
			return dropAudience
		}
		definition = serving
		botVersionID = verID
		if fromServing && !definition.Enabled {
			return dropBotDisabled
		}
	}
	if !definition.Admits(class) {
		return dropAudience
	}
	if reason := a.evalDrop(ctx, &definition, persona, class); reason != "" {
		return reason
	}
	if !definition.IsBot() || a.access.Bots == nil || class == principal.ClassOwner {
		if reason := a.budgetDrop(ctx, principalID, class); reason != "" {
			return reason
		}
	}
	found.principal = principalID
	found.class = class
	found.persona = persona
	found.botVersionID = botVersionID
	return ""
}

func (a *Adapter) routePersona(sender string) (string, bool) {
	if a.router == nil {
		return "", false
	}
	match, ok := a.router.Resolve(&auraagent.RouteScope{
		Channel: auraagent.BindingChannelEmail,
		Account: a.account.Name,
		UserID:  sender,
	})
	if !ok {
		return "", false
	}
	return match.Persona, true
}

type servingPersonaRouter interface {
	PersonaForClass(ctx context.Context, id string, class principal.Class) (auraagent.Definition, string, bool, error)
}

func (a *Adapter) personaDefinition(persona string) (auraagent.Definition, bool) {
	if a.router == nil {
		return auraagent.Definition{}, false
	}
	return a.router.Persona(persona)
}

func (a *Adapter) servingPersonaDefinition(ctx context.Context, persona string, class principal.Class) (def auraagent.Definition, versionID string, ok, fromServing bool, err error) {
	if a.router == nil {
		return auraagent.Definition{}, "", false, false, nil
	}
	if sr, ok := a.router.(servingPersonaRouter); ok && class != "" && class != principal.ClassOwner {
		def, verID, found, err := sr.PersonaForClass(ctx, persona, class)
		return def, verID, found, true, err
	}
	def, ok = a.router.Persona(persona)
	return def, "", ok, false, nil
}

func (a *Adapter) evalDrop(ctx context.Context, definition *auraagent.Definition, persona string, class principal.Class) dropReason {
	if class == principal.ClassOwner || a.access.Evals == nil || definition.Audience == auraagent.AudienceOwner {
		return ""
	}
	evaluated, err := a.access.Evals.Evaluated(ctx, persona)
	if err != nil {
		a.logger.WarnContext(ctx, "persona eval lookup failed", "component", "email", "account", a.account.Name)
	}
	if err == nil && evaluated {
		return ""
	}
	return dropPersonaEvalMissing
}

func (a *Adapter) budgetDrop(ctx context.Context, principalID string, class principal.Class) dropReason {
	if a.access.Budgets == nil || class == principal.ClassOwner {
		return ""
	}
	refusal, err := a.access.Budgets.Admit(ctx, principalID, class)
	if err != nil {
		a.logger.WarnContext(ctx, "principal budget check failed", "component", "email", "account", a.account.Name)
		return dropBudgetCheckFailed
	}
	if refusal == "" {
		return ""
	}
	return dropReason(access.BudgetDropReason(refusal))
}

func (a *Adapter) deliverToRuntime(ctx context.Context, session Session, info MessageInfo, found *admission) error {
	raw, err := session.Message(ctx, info.UID, a.cfg.MaxAttachmentBytes+messageOverhead)
	if err != nil {
		return a.fetchFailure(ctx, info.UID, err)
	}
	if int64(len(raw)) > a.cfg.MaxAttachmentBytes+messageOverhead {
		a.drop(ctx, info.UID, dropMessageTooLarge, true)
		return nil
	}
	body, readable := readableBody(raw)
	if !readable {
		a.drop(ctx, info.UID, dropMessageMalformed, false)
		return nil
	}
	if inv, isForgetMe := a.forgetMeRequest(body); isForgetMe {
		a.forgetMe(ctx, &inv, found)
		return nil
	}
	handoffReason, handoffErr := a.handoffDrop(ctx, found, body)
	if handoffErr != nil {
		return handoffErr
	}
	if handoffReason != "" {
		a.drop(ctx, info.UID, handoffReason, true)
		return nil
	}
	var budgetScopeKey string
	var budgetScopeCapMicros int64
	if definition, verID, ok, _, sErr := a.servingPersonaDefinition(ctx, found.persona, found.class); sErr == nil && ok && definition.IsBot() && a.access.Bots != nil && found.class != principal.ClassOwner {
		if verID != "" {
			found.botVersionID = verID
		}
		res, bErr := a.access.Bots.AdmitMessage(ctx, &access.BotAdmitRequest{
			BotID:             found.persona,
			PrincipalID:       found.principal,
			Account:           a.account.Name,
			DisplayName:       found.displayName,
			MessagesPerPerson: definition.BotMessagesPerPerson(),
			SpendPerDayMicros: definition.BotSpendPerDayMicros(),
			MaxPerMinute:      auraagent.DefaultBotPacePerMinute,
			FirstMessage:      definition.BotFirstMessage(),
		})
		if bErr != nil {
			a.logger.WarnContext(ctx, "bot admission check failed", "component", "email", "account", a.account.Name, "error", bErr)
			a.drop(ctx, info.UID, dropBudgetCheckFailed, true)
			return nil
		}
		switch res.Outcome {
		case access.BotOutcomeBlocked:
			a.drop(ctx, info.UID, dropBlocked, true)
			return nil
		case access.BotOutcomeSilent:
			a.drop(ctx, info.UID, dropSilent, true)
			return nil
		case access.BotOutcomeDailyLimit:
			if res.ReplyText != "" {
				a.noticeSender(ctx, found, res.ReplyText)
			}
			a.drop(ctx, info.UID, dropBudgetExhausted, true)
			return nil
		case access.BotOutcomeRateLimited:
			a.drop(ctx, info.UID, dropRateLimited, true)
			return nil
		default:
			if res.DisclosureText != "" {
				a.noticeSender(ctx, found, res.DisclosureText)
			}
			budgetScopeKey = res.BudgetScopeKey
			budgetScopeCapMicros = res.BudgetScopeCapMicros
		}
	}
	stage, err := stageAttachments(raw, a.cfg.MaxAttachmentBytes)
	if err != nil {
		a.logger.WarnContext(ctx, "email attachment staging failed", "component", "email", "account", a.account.Name)
		a.drop(ctx, info.UID, dropAttachmentFailed, true)
		return nil
	}
	defer stage.discard()
	text := turnInput(found.subject, body)
	if text == "" && len(stage.items) == 0 {
		a.drop(ctx, info.UID, dropEmptyContent, false)
		return nil
	}
	if err := a.sessions.EnsureSession(ctx, found.session, found.principal, found.persona); err != nil {
		return fault.Wrap(ErrorCodeIntakeFailed, "session is not ensurable", err)
	}
	summaries, images, err := a.storeAttachments(ctx, stage, found)
	if err == nil && len(summaries) > 0 {
		err = attachArtifacts(found, summaries)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.logger.WarnContext(ctx, "email attachment intake failed", "component", "email", "account", a.account.Name)
		a.drop(ctx, info.UID, dropAttachmentFailed, true)
		return nil
	}
	deliveries := a.sessionDeliveries(ctx, found.session)
	parts := splitEmailBody(found.subject, body, deliveries)
	if len(parts) == 0 {
		detail := "document"
		if len(stage.items) > 0 {
			detail = emailAttachmentDetail(stage.items[0].mediaType)
		}
		parts = []runtimeingress.InputPart{{
			Text:   attachmentOnlyText,
			Source: runtimeingress.PartSourceAttachment,
			Detail: detail,
		}}
		for _, image := range images {
			if len(image) > 0 {
				parts = append(parts, runtimeingress.InputPart{
					Image:  image,
					Source: runtimeingress.PartSourceAttachment,
					Detail: "image",
				})
			}
		}
	} else {
		for i := range stage.items {
			if i < len(images) && len(images[i]) > 0 {
				parts = append(parts, runtimeingress.InputPart{
					Image:  images[i],
					Source: runtimeingress.PartSourceAttachment,
					Detail: "image",
				})
				continue
			}
			parts = append(parts, runtimeingress.InputPart{
				Text:   attachmentOnlyText,
				Source: runtimeingress.PartSourceAttachment,
				Detail: emailAttachmentDetail(stage.items[i].mediaType),
			})
		}
	}
	envelope := &runtimeingress.IngressEnvelope{
		Source:               a.source(),
		AgentID:              found.persona,
		BotVersionID:         found.botVersionID,
		ExternalID:           a.source() + ":" + found.messageID,
		PrincipalID:          found.principal,
		PrincipalClass:       string(found.class),
		ConversationID:       found.session,
		ReplyContext:         found.reply,
		Parts:                parts,
		ReceivedAt:           time.Now().UTC(),
		BudgetScopeKey:       budgetScopeKey,
		BudgetScopeCapMicros: budgetScopeCapMicros,
	}
	a.rememberSession(found)
	if _, err := a.sink.Accept(ctx, envelope); err != nil {
		if retryableIntake(err) {
			return fault.Wrap(ErrorCodeIntakeFailed, "runtime did not accept the message", err)
		}
		a.drop(ctx, info.UID, dropIntakeRejected, true)
		return nil
	}
	if a.admitted != nil {
		a.admitted(ctx, found.class)
	}
	return nil
}

func retryableIntake(err error) bool {
	code, ok := fault.CodeOf[turn.ErrorCode](err)
	if !ok {
		return true
	}
	switch code {
	case turn.ErrorCodeRuntimeOverloaded, turn.ErrorCodeStorageUnavailable, turn.ErrorCodeRuntimeInternal:
		return true
	default:
		return false
	}
}

func (a *Adapter) threadSession(ctx context.Context, persona, root, principalID string) (string, error) {
	base := runtimeingress.SessionKey(persona, a.source(), "thread:"+digestOf(root))
	owner, found, err := a.sessions.SessionOwner(ctx, base)
	if err != nil {
		return "", err
	}
	if !found || owner == principalID {
		return base, nil
	}
	return base + "/principal:" + digestOf(principalID), nil
}

func (a *Adapter) sessionDeliveries(ctx context.Context, sessionID string) []string {
	local := a.sent.list(sessionID)
	if a.deliveries == nil {
		return local
	}
	stored, err := a.deliveries.SessionDeliveries(ctx, sessionID)
	if err != nil {
		a.logger.WarnContext(ctx, "email delivery history lookup failed", "component", "email", "account", a.account.Name)
		return local
	}
	if len(local) == 0 {
		return stored
	}
	return append(stored, local...)
}

func readableBody(raw []byte) (string, bool) {
	body, err := messageBody(raw)
	return body, err == nil
}
