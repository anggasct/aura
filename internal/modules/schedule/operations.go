package schedule

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	reminderLimitPerSession        = 10
	reminderLimitPerHour           = 30
	reminderSessionWindow          = 24 * time.Hour
	reminderRateLimiterMaxSessions = 1024
)

type OwnerDestination interface {
	OwnerRoute() (alias, route string)
}

type WorkflowChecker func(ctx context.Context, id string) error

type WebToolsOffered func(ctx context.Context) (offered bool, err error)

type TriggerPinResolver interface {
	ResolveTriggerPin(ctx context.Context, skillID, script string) (sha256Hex string, err error)
}

type RunOutputReader interface {
	LookupRunOutputs(ctx context.Context, occurrences []Occurrence) (map[string]string, error)
}

type ChannelAliasResolver interface {
	OwnerChannelAlias(channel string) string
}

type PrivacyContextChecker interface {
	IsPrivateContext(ctx context.Context, sessionID, agentID string) bool
}

type OperationDeps struct {
	Config          Config
	Store           *SQLiteStore
	Service         *Service
	Starter         Starter
	Turns           TurnRunner
	WorkflowChecker WorkflowChecker
	Routines        RoutinePort
	WebTools        WebToolsOffered
	Owner           OwnerDestination
	ChannelAliases  ChannelAliasResolver
	TriggerPin      TriggerPinResolver
	RunOutputs      RunOutputReader
	Timezone        TimezoneResolver
	Changes         AutomationsChangeNotifier
	Draft           DraftCompleter
	Vault           *secret.Vault
	SecretSource    secret.Source
	Privacy         PrivacyContextChecker
	Now             func() time.Time
}

type reminderRateLimiter struct {
	mu          sync.Mutex
	bySession   map[string][]time.Time
	hourlyTimes []time.Time
}

func (l *reminderRateLimiter) allow(sessionID string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	keptHourly := l.hourlyTimes[:0]
	for _, t := range l.hourlyTimes {
		if t.After(cutoff) {
			keptHourly = append(keptHourly, t)
		}
	}
	l.hourlyTimes = keptHourly
	if len(l.hourlyTimes) >= reminderLimitPerHour {
		return fault.New(ErrorCodeRateLimited, "too many reminders created in the last hour")
	}
	sessionCutoff := now.Add(-reminderSessionWindow)
	for sid, list := range l.bySession {
		kept := list[:0]
		for _, t := range list {
			if t.After(sessionCutoff) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(l.bySession, sid)
		} else {
			l.bySession[sid] = kept
		}
	}
	if sessionID != "" {
		if l.bySession == nil {
			l.bySession = map[string][]time.Time{}
		}
		list := l.bySession[sessionID]
		if len(list) >= reminderLimitPerSession {
			return fault.New(ErrorCodeRateLimited, "too many reminders created in this chat")
		}
		if len(list) == 0 && len(l.bySession) >= reminderRateLimiterMaxSessions {
			var oldestKey string
			var oldestTime time.Time
			for sid, ts := range l.bySession {
				last := ts[len(ts)-1]
				if oldestKey == "" || last.Before(oldestTime) {
					oldestKey = sid
					oldestTime = last
				}
			}
			if oldestKey != "" {
				delete(l.bySession, oldestKey)
			}
		}
		l.bySession[sessionID] = append(list, now)
	}
	l.hourlyTimes = append(l.hourlyTimes, now)
	return nil
}

type Operations struct {
	mu             sync.RWMutex
	config         Config
	store          *SQLiteStore
	service        *Service
	starter        Starter
	turns          TurnRunner
	workflow       WorkflowChecker
	routines       RoutinePort
	webTools       WebToolsOffered
	owner          OwnerDestination
	channelAliases ChannelAliasResolver
	triggerPin     TriggerPinResolver
	runOutputs     RunOutputReader
	tzResolver     TimezoneResolver
	changes        AutomationsChangeNotifier
	draft          DraftCompleter
	vault          *secret.Vault
	secretSource   secret.Source
	privacy        PrivacyContextChecker
	reminderLimit  reminderRateLimiter
	now            func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule operation deps must not be nil")
	}
	if deps.Store == nil || deps.Service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule operations need the job store and service")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		config:         deps.Config,
		store:          deps.Store,
		service:        deps.Service,
		starter:        deps.Starter,
		turns:          deps.Turns,
		workflow:       deps.WorkflowChecker,
		routines:       deps.Routines,
		webTools:       deps.WebTools,
		owner:          deps.Owner,
		channelAliases: deps.ChannelAliases,
		triggerPin:     deps.TriggerPin,
		runOutputs:     deps.RunOutputs,
		tzResolver:     deps.Timezone,
		changes:        deps.Changes,
		draft:          deps.Draft,
		vault:          deps.Vault,
		secretSource:   deps.SecretSource,
		privacy:        deps.Privacy,
		now:            now,
	}, nil
}

func (o *Operations) UpdateConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	o.mu.Lock()
	o.config = *cfg
	o.mu.Unlock()
}

func (o *Operations) currentConfig() Config {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.config
}

func (o *Operations) ownerTimezone() string {
	if o.tzResolver != nil {
		return strings.TrimSpace(o.tzResolver.OwnerTimezone())
	}
	return ""
}

func (o *Operations) notifyChanged(ctx context.Context, id string) {
	if o.changes != nil {
		o.changes.NotifyAutomationsChanged(ctx, "automations", id)
	}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAdd, Handle: o.add, Preview: o.previewAdd},
		{ID: operationUpdate, Handle: o.update, Preview: o.previewUpdate},
		{ID: operationDel, Handle: o.deleteJob},
		{ID: operationList, Handle: o.list},
		{ID: operationPause, Handle: o.setState(JobPaused)},
		{ID: operationResum, Handle: o.resume},
		{ID: operationNow, Handle: o.runNow},
		{ID: operationConf, Handle: o.confirm, Preview: o.previewConfirm},
		{ID: operationRuns, Handle: o.runs},
		{ID: operationTest, Handle: o.testAutomation},
	}
}

func (o *Operations) ReminderBindings() []operation.Binding {
	return []operation.Binding{
		{
			ID:     operationReminderAdd,
			Handle: o.addReminder,
		},
	}
}

func (o *Operations) AutomationBindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAutoDraft, Handle: o.draftAutomation},
		{ID: operationAutoStartsSet, Handle: o.setStarts, Preview: o.previewStartsSet},
	}
}

func (o *Operations) checkReminderRateLimit(_ context.Context, call *operation.Call) error {
	sessionID := ""
	if call != nil {
		sessionID = call.Caller.SessionID
	}
	return o.reminderLimit.allow(sessionID, o.now().UTC())
}

type addInput struct {
	Name        string          `json:"name"`
	Schedule    string          `json:"schedule"`
	When        json.RawMessage `json:"when"`
	Timezone    string          `json:"timezone"`
	Channel     string          `json:"channel"`
	Destination string          `json:"destination"`
	Places      []string        `json:"places"`
	Prompt      string          `json:"prompt"`
	Workflow    string          `json:"workflow"`
	Context     string          `json:"context"`
	Access      string          `json:"access"`
	Tell        string          `json:"tell"`
	Input       json.RawMessage `json:"input"`
	Overlap     string          `json:"overlap"`
	Grace       string          `json:"grace"`
	Trigger     json.RawMessage `json:"trigger"`
}

type updateInput struct {
	ID            string          `json:"id"`
	Version       int64           `json:"version"`
	Name          *string         `json:"name"`
	When          json.RawMessage `json:"when"`
	Schedule      *string         `json:"schedule"`
	Timezone      *string         `json:"timezone"`
	Prompt        *string         `json:"prompt"`
	Access        *string         `json:"access"`
	Tell          *string         `json:"tell"`
	Places        []string        `json:"places"`
	MaxCostMicros *int64          `json:"max_cost_micros"`
	Overlap       *string         `json:"overlap"`
	Grace         *string         `json:"grace"`
}

type reminderAddInput struct {
	Text     string          `json:"text"`
	When     json.RawMessage `json:"when"`
	Title    string          `json:"title"`
	Timezone string          `json:"timezone"`
	Ring     *bool           `json:"ring"`
	Private  bool            `json:"private"`
}

type testInput struct {
	Spec struct {
		ID            string          `json:"id"`
		Name          string          `json:"name"`
		Prompt        string          `json:"prompt"`
		When          json.RawMessage `json:"when"`
		Schedule      string          `json:"schedule"`
		Timezone      string          `json:"timezone"`
		Context       string          `json:"context"`
		Access        string          `json:"access"`
		Tell          string          `json:"tell"`
		Places        []string        `json:"places"`
		MaxCostMicros int64           `json:"max_cost_micros"`
	} `json:"spec"`
}

type draftInput struct {
	Text string `json:"text"`
}

type triggerInput struct {
	SkillID        string `json:"skill_id"`
	Script         string `json:"script"`
	Mode           string `json:"mode"`
	Timeout        string `json:"timeout"`
	AlertOnFailure *bool  `json:"alert_on_failure"`
}

func decodeTriggerInput(raw json.RawMessage) (*triggerInput, int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, 0, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var parsed triggerInput
	if err := dec.Decode(&parsed); err != nil {
		return nil, 0, usage("trigger must be a JSON object with skill_id, script, and optional mode, timeout, alert_on_failure")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, 0, usage("trigger must be a single JSON object")
	}
	if strings.TrimSpace(parsed.SkillID) == "" || len(parsed.SkillID) > 256 {
		return nil, 0, usage("trigger.skill_id must not be blank")
	}
	if err := trigger.ValidateScriptPath(parsed.Script); err != nil {
		return nil, 0, usage(err.Error())
	}
	if parsed.Mode == "" {
		parsed.Mode = trigger.ModeLLMTurn
	}
	if !trigger.ValidMode(parsed.Mode) {
		return nil, 0, usage("trigger.mode must be llm_turn or direct_broadcast")
	}
	timeoutSeconds := 0
	if strings.TrimSpace(parsed.Timeout) != "" {
		d, err := time.ParseDuration(parsed.Timeout)
		if err != nil {
			return nil, 0, usage("trigger.timeout is not a valid duration")
		}
		if d < time.Second || d > trigger.MaxTimeout || d%time.Second != 0 {
			return nil, 0, usage("trigger.timeout must be whole seconds between 1s and 60s")
		}
		timeoutSeconds = int(d / time.Second)
	}
	return &parsed, timeoutSeconds, nil
}

type jobInput struct {
	ID      string `json:"id"`
	Limit   int    `json:"limit"`
	Context string `json:"context"`
	Undo    bool   `json:"undo"`
}

func decodeInput(call *operation.Call, into any) error {
	if err := json.Unmarshal(call.Input, into); err != nil {
		return operation.NewError(operation.ErrorCodeInputInvalid, "the input cannot be read")
	}
	return nil
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func (o *Operations) jobID(call *operation.Call) (string, error) {
	var in jobInput
	if err := decodeInput(call, &in); err != nil {
		return "", err
	}
	if strings.TrimSpace(in.ID) == "" {
		return "", usage("the job id must not be blank")
	}
	return in.ID, nil
}

func (o *Operations) ownerTarget() (alias, route string, ok bool) {
	if o.owner != nil {
		alias, route = o.owner.OwnerRoute()
	}
	if alias == "" || route == "" {
		return "", "", false
	}
	return alias, route, true
}

func (o *Operations) sanitizeReminderText(ctx context.Context, raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", usage("reminder text must not be empty")
	}
	text = secret.RedactSensitive(text, o.vault)
	var screen secret.Screen
	if o.secretSource != nil {
		if snap, err := o.secretSource.Snapshot(ctx); err == nil {
			screen = snap
		}
	}
	if _, matched := secret.MatchSensitive(text, screen); matched {
		return "", usage("reminder text cannot contain secrets or credentials")
	}
	text = strings.TrimSpace(tools.EscapeDisplayText(text))
	if text == "" {
		return "", usage("reminder text must not be empty")
	}
	if utf8.RuneCountInString(text) > MaxReminderPromptRunes {
		return "", usage(fmt.Sprintf("reminder text must not exceed %d characters", MaxReminderPromptRunes))
	}
	return text, nil
}

func (o *Operations) resolvePlacesForReminder(caller *operation.Caller) (originChannel, originDest string, places []string) {
	places = []string{PlaceApp}
	originChannel = PlaceApp
	originDest = "owner"
	if caller != nil && o.channelAliases != nil {
		ch := strings.ToLower(strings.TrimSpace(caller.Channel))
		if ch == "" {
			ch, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(caller.Origin)), ":")
		}
		if ch == "telegram" || ch == "discord" {
			if alias := strings.TrimSpace(o.channelAliases.OwnerChannelAlias(ch)); alias != "" {
				places = append(places, alias)
			}
		}
	}
	return originChannel, originDest, places
}

func (o *Operations) ownerAllowedPlaces() map[string]bool {
	allowed := map[string]bool{PlaceApp: true}
	if alias, _, ok := o.ownerTarget(); ok && strings.TrimSpace(alias) != "" {
		allowed[strings.TrimSpace(alias)] = true
	}
	if o.channelAliases != nil {
		for _, ch := range []string{"telegram", "discord"} {
			if alias := strings.TrimSpace(o.channelAliases.OwnerChannelAlias(ch)); alias != "" {
				allowed[alias] = true
			}
		}
	}
	return allowed
}

func (o *Operations) validateOwnerPlaces(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, usage("places must not be empty")
	}
	allowed := o.ownerAllowedPlaces()
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, entry := range raw {
		p := strings.TrimSpace(entry)
		if p == "" {
			return nil, usage("places must not contain blank entries")
		}
		if !allowed[p] {
			return nil, usage("destination place is not an allowed owner channel")
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func (o *Operations) sanitizeName(ctx context.Context, raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", usage("name must not be empty")
	}
	text = secret.RedactSensitive(text, o.vault)
	var screen secret.Screen
	if o.secretSource != nil {
		if snap, err := o.secretSource.Snapshot(ctx); err == nil {
			screen = snap
		}
	}
	if _, matched := secret.MatchSensitive(text, screen); matched {
		return "", usage("name cannot contain secrets or credentials")
	}
	text = strings.TrimSpace(tools.EscapeDisplayText(text))
	if text == "" {
		return "", usage("name must not be empty")
	}
	if utf8.RuneCountInString(text) > maxNameRunes {
		return "", usage(fmt.Sprintf("name must not exceed %d characters", maxNameRunes))
	}
	return text, nil
}

func (o *Operations) addReminder(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	if call.Caller.Class != principal.ClassOwner {
		return operation.Result{}, operation.NotPerformed(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "only the owner can create reminders"))
	}
	if call.Caller.Origin == string(turn.OriginSchedule) || call.Caller.Origin == string(turn.OriginWorkflow) || call.Caller.Origin == string(turn.OriginChild) {
		return operation.Result{}, operation.NotPerformed(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "automations cannot create reminders"))
	}
	var in reminderAddInput
	if err := decodeInput(call, &in); err != nil {
		return operation.Result{}, err
	}
	sanitized, err := o.sanitizeReminderText(ctx, in.Text)
	if err != nil {
		return operation.Result{}, err
	}
	rawWhen, err := ParseWhenJSON(string(in.When))
	if err != nil {
		return operation.Result{}, usage(err.Error())
	}
	cfg := o.currentConfig()
	tz := strings.TrimSpace(in.Timezone)
	_, loc, err := ResolveJobLocation(&Job{Timezone: tz}, o.ownerTimezone(), cfg.DefaultTimezone)
	if err != nil {
		return operation.Result{}, usage(err.Error())
	}
	now := o.now().UTC()
	resolvedWhen, defaultRing, err := ResolveWhen(&rawWhen, loc, now, cfg.EffectiveDayReminderTime())
	if err != nil {
		return operation.Result{}, usage(err.Error())
	}
	ring := defaultRing
	if in.Ring != nil {
		ring = *in.Ring
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = sanitized
		if utf8.RuneCountInString(title) > 64 {
			title = string([]rune(title)[:64])
		}
	} else {
		var nameErr error
		title, nameErr = o.sanitizeName(ctx, title)
		if nameErr != nil {
			return operation.Result{}, nameErr
		}
	}
	if err := o.checkReminderRateLimit(ctx, call); err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	isPrivate := in.Private
	if !isPrivate && o.privacy != nil && o.privacy.IsPrivateContext(ctx, call.Caller.SessionID, call.Caller.AgentID) {
		isPrivate = true
	}
	originChannel, originDest, places := o.resolvePlacesForReminder(&call.Caller)
	taintSrc := callerTaintSource(&call.Caller)
	spec := &JobSpec{
		Name:                title,
		When:                &resolvedWhen,
		CronExpression:      DeriveCronExpression(&resolvedWhen),
		Timezone:            tz,
		Prompt:              sanitized,
		OriginChannel:       originChannel,
		OriginDestination:   originDest,
		Places:              places,
		OverlapPolicy:       OverlapSkip,
		CatchUpGraceSeconds: int64(ReminderRecoveryWindow.Seconds()),
		Context:             ContextFull,
		TaintSource:         taintSrc,
		Access:              AccessLook,
		Tell:                TellAlways,
		Mode:                JobModeRemind,
		Ring:                ring,
		Private:             isPrivate,
	}
	line := FormatReminderLine(&resolvedWhen, loc, now)
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		job, err := o.service.Create(ctx, spec)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		var occID string
		if job.State == JobActive {
			if nextInst, _, nErr := NextFireForJob(&job, o.ownerTimezone(), cfg.DefaultTimezone, now); nErr == nil {
				occID = occurrenceID(job.ID, nextInst)
			}
			if err := StartNext(ctx, &NextRequest{
				Starter:         o.starter,
				Job:             &job,
				After:           now,
				OwnerTimezone:   o.ownerTimezone(),
				DefaultTimezone: cfg.DefaultTimezone,
			}); err != nil && !isNoNextFire(err) {
				return operation.Result{}, err
			}
		}
		o.notifyChanged(ctx, job.ID)
		return encodeResult(map[string]any{
			"id":            job.ID,
			"occurrence_id": occID,
			"kind":          "reminder",
			"line":          line,
			"state":         job.State,
			"undo_action":   operationDel,
			"edit_target":   "edit",
		})
	})
}

func (o *Operations) spec(ctx context.Context, call *operation.Call) (*JobSpec, error) {
	var in addInput
	if err := decodeInput(call, &in); err != nil {
		return nil, err
	}
	cfg := o.currentConfig()
	trig, trigTimeoutSeconds, err := decodeTriggerInput(in.Trigger)
	if err != nil {
		return nil, err
	}
	hasWhen := len(bytes.TrimSpace(in.When)) > 0 && !bytes.Equal(bytes.TrimSpace(in.When), []byte("null"))
	if !hasWhen && strings.TrimSpace(in.Schedule) == "" {
		return nil, usage("either when or schedule is required")
	}
	if trig != nil {
		if in.Workflow != "" || len(in.Input) > 0 {
			return nil, usage("trigger is not supported with workflow jobs")
		}
		if trig.Mode == trigger.ModeDirectBroadcast {
			if in.Prompt != "" || in.Context != "" {
				return nil, usage("direct_broadcast trigger job must not set prompt or context")
			}
		} else {
			if in.Prompt == "" {
				return nil, usage("prompt is required with an llm_turn trigger")
			}
			if in.Context == "" && !hasWhen {
				return nil, usage("context is required with a prompt: full or web_only")
			}
		}
	} else {
		if (in.Prompt == "") == (in.Workflow == "") {
			return nil, usage("exactly one of prompt or workflow is required")
		}
		if len(in.Input) > 0 && in.Workflow == "" {
			return nil, usage("input requires workflow")
		}
		if in.Prompt != "" && in.Context == "" && !hasWhen {
			return nil, usage("context is required with a prompt: full or web_only")
		}
		if in.Workflow != "" && in.Context != "" {
			return nil, usage("context applies to a prompt, not to a workflow")
		}
	}
	if err := validateWorkflowInput(in.Input); err != nil {
		return nil, err
	}
	var triggerSHA256 string
	if trig != nil {
		if o.triggerPin == nil {
			return nil, operation.NotPerformed(ErrorCodeCapabilityUnavailable,
				fault.New(ErrorCodeCapabilityUnavailable, "trigger script resolution is not configured"))
		}
		digest, err := o.triggerPin.ResolveTriggerPin(ctx, trig.SkillID, trig.Script)
		if err != nil {
			return nil, usage(err.Error())
		}
		if !trigger.ValidSHA256(digest) {
			return nil, usage("resolved trigger script digest is not valid")
		}
		triggerSHA256 = digest
	}

	var parsedWhen *When
	tz := strings.TrimSpace(in.Timezone)
	cronExpr := strings.TrimSpace(in.Schedule)
	if hasWhen {
		rawWhen, wErr := ParseWhenJSON(string(in.When))
		if wErr != nil {
			return nil, usage(wErr.Error())
		}
		_, loc, locErr := ResolveJobLocation(&Job{Timezone: tz}, o.ownerTimezone(), cfg.DefaultTimezone)
		if locErr != nil {
			return nil, usage(locErr.Error())
		}
		resolved, _, rErr := ResolveWhen(&rawWhen, loc, o.now().UTC(), cfg.EffectiveDayReminderTime())
		if rErr != nil {
			return nil, usage(rErr.Error())
		}
		parsedWhen = &resolved
		cronExpr = DeriveCronExpression(&resolved)
	} else {
		tz = cmp.Or(tz, cfg.DefaultTimezone)
	}

	channel, destination := strings.TrimSpace(in.Channel), strings.TrimSpace(in.Destination)
	places := in.Places
	if call.Caller.Surface == operation.SurfaceAgent {
		if len(places) > 0 {
			validated, vErr := o.validateOwnerPlaces(places)
			if vErr != nil {
				return nil, vErr
			}
			places = validated
			channel, destination = PlaceApp, "owner"
			for _, p := range places {
				if p == PlaceApp {
					continue
				}
				if alias, route, ok := o.ownerTarget(); ok && p == alias {
					channel, _, _ = strings.Cut(route, ":")
					destination = alias
					break
				}
				if o.channelAliases != nil {
					if p == o.channelAliases.OwnerChannelAlias("telegram") {
						channel = "telegram"
						destination = p
						break
					}
					if p == o.channelAliases.OwnerChannelAlias("discord") {
						channel = "discord"
						destination = p
						break
					}
				}
			}
		} else if alias, route, ok := o.ownerTarget(); ok {
			channel, _, _ = strings.Cut(route, ":")
			destination = alias
			places = []string{alias}
		} else {
			channel = PlaceApp
			destination = "owner"
			places = []string{PlaceApp}
		}
	} else {
		if channel == "" && destination == "" {
			channel = PlaceApp
			destination = "owner"
			if len(places) == 0 {
				places = []string{PlaceApp}
			}
		} else if len(places) == 0 {
			if channel == PlaceApp {
				places = []string{PlaceApp}
			} else {
				places = []string{destination}
			}
		}
	}

	graceSeconds := int64(time.Duration(cfg.DefaultCatchUpGrace).Seconds())
	if in.Grace != "" {
		grace, err := time.ParseDuration(in.Grace)
		if err != nil {
			return nil, usage("grace is not a duration")
		}
		graceSeconds = int64(grace.Seconds())
	}
	ctxVal := in.Context
	if ctxVal == "" && hasWhen && in.Prompt != "" {
		ctxVal = ContextFull
	}
	spec := &JobSpec{
		Name:                in.Name,
		CronExpression:      cronExpr,
		When:                parsedWhen,
		Timezone:            tz,
		Prompt:              in.Prompt,
		OriginChannel:       channel,
		OriginDestination:   destination,
		Places:              places,
		OverlapPolicy:       cmp.Or(in.Overlap, OverlapSkip),
		CatchUpGraceSeconds: graceSeconds,
		WorkflowID:          in.Workflow,
		WorkflowInput:       string(in.Input),
		Context:             ctxVal,
		TaintSource:         callerTaintSource(&call.Caller),
		Access:              in.Access,
		Tell:                in.Tell,
		Mode:                JobModeRun,
	}
	if trig != nil {
		spec.TriggerSkillID = trig.SkillID
		spec.TriggerScript = trig.Script
		spec.TriggerScriptSHA256 = triggerSHA256
		spec.TriggerMode = trig.Mode
		spec.TriggerTimeoutSeconds = trigTimeoutSeconds
		spec.TriggerAlertOnFailure = trig.AlertOnFailure
	}
	if err := validateJobSpec(spec); err != nil {
		return nil, invalidSpec(err)
	}
	return spec, nil
}

func callerTaintSource(caller *operation.Caller) string {
	if !caller.Tainted && caller.TaintSource == "" {
		return ""
	}
	return cmp.Or(caller.TaintSource, unknownTaintLabel)
}

func invalidSpec(err error) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, err.Error())
}

func (o *Operations) checkWorkflow(ctx context.Context, spec *JobSpec) error {
	if spec.WorkflowID == "" {
		return nil
	}
	if o.workflow == nil {
		return fault.New(ErrorCodeInvalidArgument, "workflow checker must not be nil")
	}
	return o.workflow(ctx, spec.WorkflowID)
}

const noWebToolsDetail = "a web-only job needs web_search or web_fetch, and the persona that runs scheduled jobs lists neither for the owner; add one to its tools or use the full context"

func (o *Operations) checkRun(ctx context.Context, spec *JobSpec) error {
	if err := o.checkWorkflow(ctx, spec); err != nil {
		return err
	}
	if spec.WorkflowID != "" || spec.Context != ContextWebOnly || o.webTools == nil {
		return nil
	}
	offered, err := o.webTools(ctx)
	if err == nil && !offered {
		return operation.NewError(operation.ErrorCodeInputInvalid, noWebToolsDetail)
	}
	return nil
}

func (o *Operations) previewAdd(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	spec, err := o.spec(ctx, call)
	if err != nil {
		return operation.Preview{}, err
	}
	if err := o.checkRun(ctx, spec); err != nil {
		return operation.Preview{}, err
	}
	return previewOf(spec, o.routeOf(spec.OriginDestination)), nil
}

func (o *Operations) routeOf(destination string) string {
	if o.owner == nil {
		return ""
	}
	if alias, route := o.owner.OwnerRoute(); alias == destination {
		return route
	}
	return ""
}

const contextNone = "-"

const (
	contextFullLine    = "Context: full (the persona's memory, profile, knowledge and skills, and its tools)"
	contextWebOnlyLine = "Context: web only (no memory, profile, knowledge or skills; tools web_search and web_fetch)"
	webOnlyLeavesLine  = "This prompt's text may be sent to any website the run visits."
)

func contextLines(value string) []string {
	if value == ContextWebOnly {
		return []string{contextWebOnlyLine, webOnlyLeavesLine}
	}
	return []string{contextFullLine}
}

func triggerPreviewLine(skillID, script, digest, mode string, timeoutSeconds int) string {
	shortDigest := digest
	if len(shortDigest) > 12 {
		shortDigest = shortDigest[:12]
	}
	timeout := trigger.DefaultTimeout
	if timeoutSeconds > 0 {
		timeout = time.Duration(timeoutSeconds) * time.Second
	}
	return fmt.Sprintf("Trigger: %s:%s (sha256:%s, mode: %s, timeout: %s)", skillID, script, shortDigest, mode, timeout)
}

func previewOf(spec *JobSpec, route string) operation.Preview {
	tzDisplay := spec.Timezone
	if tzDisplay == "" {
		tzDisplay = "owner timezone"
	}
	lines := []string{
		fmt.Sprintf("Schedule: %s (%s)", spec.CronExpression, tzDisplay),
		"Name: " + spec.Name,
	}
	if spec.hasTrigger() {
		lines = append(lines, triggerPreviewLine(spec.TriggerSkillID, spec.TriggerScript, spec.TriggerScriptSHA256, spec.TriggerMode, spec.TriggerTimeoutSeconds))
	}
	switch {
	case spec.WorkflowID != "":
		lines = append(lines, "Starts workflow: "+spec.WorkflowID)
		if spec.WorkflowInput != "" {
			lines = append(lines, "Workflow input: "+spec.WorkflowInput)
		}
	case spec.TriggerMode == trigger.ModeDirectBroadcast:
		lines = append(lines, "Mode: direct_broadcast (no LLM turn)")
	default:
		lines = append(lines, "Runs prompt: "+spec.Prompt)
		lines = append(lines, contextLines(spec.Context)...)
	}
	lines = append(lines,
		"Channel: "+spec.OriginChannel,
		"Destination alias: "+spec.OriginDestination,
	)
	if route != "" {
		lines = append(lines, "Delivers to: "+route)
	}
	if spec.When != nil {
		if encodedWhen, mErr := EncodeWhenJSON(spec.When); mErr == nil {
			lines = append(lines, "When: "+encodedWhen)
		}
	}
	if spec.Access != "" {
		lines = append(lines, "Access: "+spec.Access)
	}
	if spec.Tell != "" {
		lines = append(lines, "Tell: "+spec.Tell)
	}
	if len(spec.Places) > 1 || (len(spec.Places) == 1 && spec.Places[0] != spec.OriginDestination && (spec.OriginChannel != PlaceApp || spec.Places[0] != PlaceApp)) {
		lines = append(lines, "Places: "+strings.Join(spec.Places, ", "))
	}
	if spec.MaxCostMicros > 0 {
		lines = append(lines, fmt.Sprintf("Max cost micros: %d", spec.MaxCostMicros))
	}
	if spec.OverlapPolicy != "" && spec.OverlapPolicy != OverlapSkip {
		lines = append(lines, "Overlap: "+spec.OverlapPolicy)
	}
	if spec.CatchUpGraceSeconds > 0 && spec.CatchUpGraceSeconds != int64(time.Duration(Default().DefaultCatchUpGrace).Seconds()) {
		lines = append(lines, fmt.Sprintf("Grace seconds: %d", spec.CatchUpGraceSeconds))
	}
	digestInput := strings.Join(lines, "\n")
	digestInput += fmt.Sprintf("\ntimezone=%s\naccess=%s\ntell=%s\nplaces=%s\nmax_cost_micros=%d\noverlap=%s\ngrace=%d",
		spec.Timezone, spec.Access, spec.Tell, strings.Join(spec.Places, ","), spec.MaxCostMicros, spec.OverlapPolicy, spec.CatchUpGraceSeconds)
	if spec.When != nil {
		if encodedWhen, mErr := EncodeWhenJSON(spec.When); mErr == nil {
			digestInput += "\nwhen=" + encodedWhen
		}
	}
	if spec.hasTrigger() {
		digestInput += fmt.Sprintf("\ntrigger_sha256=%s\ntrigger_alert_on_failure=%t", spec.TriggerScriptSHA256, spec.alertOnFailure())
	}
	sum := sha256.Sum256([]byte(digestInput))
	return operation.Preview{Lines: lines, Digest: hex.EncodeToString(sum[:])}
}

func (o *Operations) add(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	spec, err := o.spec(ctx, call)
	if err != nil {
		return operation.Result{}, err
	}
	if call.PreviewDigest != "" && previewOf(spec, o.routeOf(spec.OriginDestination)).Digest != call.PreviewDigest {
		detail := "the owner destination changed after the preview"
		if spec.hasTrigger() {
			detail = "the owner destination or pinned trigger script changed after the preview"
		}
		return operation.Result{}, operation.NotPerformed(operation.ErrorCodePreviewStale,
			operation.NewError(operation.ErrorCodePreviewStale, detail))
	}
	if err := o.checkRun(ctx, spec); err != nil {
		return operation.Result{}, err
	}
	cfg := o.currentConfig()
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		job, err := o.service.Create(ctx, spec)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if job.State == JobActive {
			if err := StartNext(ctx, &NextRequest{
				Starter:         o.starter,
				Job:             &job,
				After:           o.now().UTC(),
				OwnerTimezone:   o.ownerTimezone(),
				DefaultTimezone: cfg.DefaultTimezone,
			}); err != nil && !isNoNextFire(err) {
				return operation.Result{}, err
			}
		}
		o.notifyChanged(ctx, job.ID)
		return encodeResult(map[string]any{"id": job.ID, "state": job.State, "version": job.Version})
	})
}

func (o *Operations) parseUpdate(ctx context.Context, call *operation.Call) (Job, *JobUpdate, int64, error) {
	var in updateInput
	if err := decodeInput(call, &in); err != nil {
		return Job{}, nil, 0, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return Job{}, nil, 0, usage("the job id must not be blank")
	}
	if in.Version <= 0 {
		return Job{}, nil, 0, usage("version must be positive")
	}
	current, err := o.service.Get(ctx, in.ID)
	if err != nil {
		return Job{}, nil, 0, operation.ModuleFailure[ErrorCode](err)
	}
	if current.State == JobDeleted {
		return Job{}, nil, 0, usage("deleted jobs cannot be updated")
	}
	cfg := o.currentConfig()
	upd := &JobUpdate{
		Timezone:      in.Timezone,
		Access:        in.Access,
		Tell:          in.Tell,
		MaxCostMicros: in.MaxCostMicros,
		OverlapPolicy: in.Overlap,
	}
	if in.Name != nil {
		sanitizedName, nErr := o.sanitizeName(ctx, *in.Name)
		if nErr != nil {
			return Job{}, nil, 0, nErr
		}
		upd.Name = &sanitizedName
	}
	if in.Prompt != nil {
		if current.IsRemind() {
			sanitized, sErr := o.sanitizeReminderText(ctx, *in.Prompt)
			if sErr != nil {
				return Job{}, nil, 0, sErr
			}
			upd.Prompt = &sanitized
		} else {
			upd.Prompt = in.Prompt
		}
	}
	if len(bytes.TrimSpace(in.When)) > 0 && !bytes.Equal(bytes.TrimSpace(in.When), []byte("null")) {
		rawWhen, wErr := ParseWhenJSON(string(in.When))
		if wErr != nil {
			return Job{}, nil, 0, usage(wErr.Error())
		}
		tz := current.Timezone
		if in.Timezone != nil {
			tz = strings.TrimSpace(*in.Timezone)
		}
		_, loc, locErr := ResolveJobLocation(&Job{Timezone: tz}, o.ownerTimezone(), cfg.DefaultTimezone)
		if locErr != nil {
			return Job{}, nil, 0, usage(locErr.Error())
		}
		resolved, ring, rErr := ResolveWhen(&rawWhen, loc, o.now().UTC(), cfg.EffectiveDayReminderTime())
		if rErr != nil {
			return Job{}, nil, 0, usage(rErr.Error())
		}
		upd.When = &resolved
		if current.IsRemind() {
			upd.Ring = &ring
		}
	} else if in.Schedule != nil {
		if _, pErr := ParseExpression(strings.TrimSpace(*in.Schedule)); pErr != nil {
			return Job{}, nil, 0, usage(pErr.Error())
		}
		upd.CronExpression = in.Schedule
	}
	if in.Grace != nil {
		grace, gErr := time.ParseDuration(*in.Grace)
		if gErr != nil {
			return Job{}, nil, 0, usage("grace is not a duration")
		}
		secs := int64(grace.Seconds())
		upd.CatchUpGraceSeconds = &secs
	}
	if in.Places != nil {
		if current.IsRemind() || call.Caller.Surface == operation.SurfaceAgent {
			validated, vErr := o.validateOwnerPlaces(in.Places)
			if vErr != nil {
				return Job{}, nil, 0, vErr
			}
			upd.Places = validated
		} else {
			if len(in.Places) == 0 {
				return Job{}, nil, 0, usage("places must not be empty")
			}
			upd.Places = in.Places
		}
		upd.PlacesSet = true
	}
	return current, upd, in.Version, nil
}

func previewUpdateOf(current *Job, upd *JobUpdate, expectedVersion int64) operation.Preview {
	lines := []string{
		"Update automation: " + current.ID,
		fmt.Sprintf("Version: %d", expectedVersion),
	}
	if upd.Name != nil {
		lines = append(lines, "Name: "+*upd.Name)
	}
	if upd.When != nil {
		whenText := DeriveCronExpression(upd.When)
		if encodedWhen, mErr := EncodeWhenJSON(upd.When); mErr == nil {
			whenText = encodedWhen
		}
		lines = append(lines, "When: "+whenText)
	} else if upd.CronExpression != nil {
		lines = append(lines, "Schedule: "+*upd.CronExpression)
	}
	if upd.Timezone != nil {
		tzDisplay := strings.TrimSpace(*upd.Timezone)
		if tzDisplay == "" {
			tzDisplay = "owner timezone"
		}
		lines = append(lines, "Timezone: "+tzDisplay)
	}
	if upd.Prompt != nil {
		lines = append(lines, "Prompt: "+*upd.Prompt)
	}
	if upd.Access != nil {
		lines = append(lines, "Access: "+*upd.Access)
	}
	if upd.Tell != nil {
		lines = append(lines, "Tell: "+*upd.Tell)
	}
	if upd.PlacesSet {
		lines = append(lines, "Places: "+strings.Join(upd.Places, ", "))
	}
	if upd.MaxCostMicros != nil {
		lines = append(lines, fmt.Sprintf("Max cost micros: %d", *upd.MaxCostMicros))
	}
	if upd.OverlapPolicy != nil {
		lines = append(lines, "Overlap: "+*upd.OverlapPolicy)
	}
	if upd.CatchUpGraceSeconds != nil {
		lines = append(lines, fmt.Sprintf("Grace seconds: %d", *upd.CatchUpGraceSeconds))
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return operation.Preview{Lines: lines, Digest: hex.EncodeToString(sum[:])}
}

func (o *Operations) previewUpdate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	current, upd, expectedVersion, err := o.parseUpdate(ctx, call)
	if err != nil {
		return operation.Preview{}, err
	}
	if current.Version != expectedVersion {
		return operation.Preview{}, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded"))
	}
	return previewUpdateOf(&current, upd, expectedVersion), nil
}

func (o *Operations) update(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	current, upd, expectedVersion, err := o.parseUpdate(ctx, call)
	if err != nil {
		return operation.Result{}, err
	}
	if call.PreviewDigest != "" && previewUpdateOf(&current, upd, expectedVersion).Digest != call.PreviewDigest {
		return operation.Result{}, stalePreview("the automation changed after the preview")
	}
	taintSrc := callerTaintSource(&call.Caller)
	callerTainted := call.Caller.Tainted || taintSrc != ""
	cfg := o.currentConfig()
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		updated, err := o.store.UpdateJob(ctx, current.ID, upd, expectedVersion, callerTainted, taintSrc, o.now().UTC())
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if updated.State == JobActive {
			if err := StartNext(ctx, &NextRequest{
				Starter:         o.starter,
				Job:             &updated,
				After:           o.now().UTC(),
				OwnerTimezone:   o.ownerTimezone(),
				DefaultTimezone: cfg.DefaultTimezone,
			}); err != nil && !isNoNextFire(err) {
				return operation.Result{}, err
			}
		}
		o.notifyChanged(ctx, updated.ID)
		return encodeResult(map[string]any{
			"id":      updated.ID,
			"state":   updated.State,
			"version": updated.Version,
		})
	})
}

func (o *Operations) testAutomation(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.turns == nil {
		return operation.Result{}, operation.NotPerformed(ErrorCodeCapabilityUnavailable,
			fault.New(ErrorCodeCapabilityUnavailable, "automation testing is not configured"))
	}
	var in testInput
	if err := decodeInput(call, &in); err != nil {
		return operation.Result{}, err
	}
	prompt := strings.TrimSpace(in.Spec.Prompt)
	if prompt == "" {
		return operation.Result{}, usage("spec.prompt must not be blank")
	}
	cfg := o.currentConfig()
	ownerID := cmp.Or(call.Caller.PrincipalID, principal.OwnerID)
	specBytes, err := json.Marshal(in.Spec)
	if err != nil {
		return operation.Result{}, usage("spec cannot be serialized")
	}
	now := o.now().UTC()
	rec, err := o.store.CreateAutomationTest(ctx, ownerID, string(specBytes), now)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	testCtx, cancel := context.WithTimeout(ctx, cfg.EffectiveTestTimeout())
	defer cancel()

	resolvedTZ, _, tzErr := ResolveJobLocation(&Job{Timezone: in.Spec.Timezone}, o.ownerTimezone(), cfg.DefaultTimezone)
	if tzErr != nil {
		resolvedTZ = "UTC"
	}
	maxCost := in.Spec.MaxCostMicros
	if maxCost <= 0 {
		maxCost = cfg.EffectiveMaxCostPerRunMicros()
	}
	tellPolicy := cmp.Or(in.Spec.Tell, TellMatters)
	started := o.now().UTC()
	res, turnErr := o.turns.RunTurn(testCtx, &TurnRequest{
		SessionID:      TestSessionPrefix + rec.ID,
		JobID:          cmp.Or(in.Spec.ID, rec.ID),
		PrincipalID:    ownerID,
		Origin:         string(turn.OriginSchedule),
		Prompt:         prompt,
		Context:        cmp.Or(in.Spec.Context, ContextFull),
		Timezone:       resolvedTZ,
		IdempotencyKey: TestSessionPrefix + rec.ID,
		Access:         AccessLook,
		Tell:           tellPolicy,
		MaxCostMicros:  maxCost,
		DryRun:         true,
	})
	finished := o.now().UTC()
	durationMS := res.DurationMS
	if durationMS <= 0 {
		durationMS = max(finished.Sub(started).Milliseconds(), 1)
	}

	outState := AutomationTestCompleted
	told := true
	text := res.Text
	reason := ""
	wouldAsk := res.WouldAsk
	if wouldAsk == nil {
		wouldAsk = []string{}
	}
	if turnErr != nil {
		outState = AutomationTestFailed
		if errors.Is(testCtx.Err(), context.DeadlineExceeded) {
			reason = FormatFailureReason("timeout")
		} else if code, ok := fault.CodeString(turnErr); ok {
			reason = FormatFailureReason(code)
		} else {
			reason = FormatFailureReason("unavailable")
		}
		told = false
		text = ""
	} else {
		if res.AutomationResultCalled && strings.TrimSpace(res.AutomationResultText) != "" {
			text = res.AutomationResultText
		}
		if !res.Succeeded {
			outState = AutomationTestFailed
			reason = cmp.Or(FormatFailureReason(res.SafeErrorCode), "Something went wrong")
		} else if tellPolicy == TellMatters &&
			res.ToolErrorCount == 0 && res.ToolTimeoutCount == 0 && res.ToolRefusalCount == 0 &&
			!res.Truncated && res.AutomationResultCalled && !res.AutomationResultTell {
			told = false
			text = ""
			reason = cmp.Or(strings.TrimSpace(res.AutomationResultReason), "Nothing to report")
		}
	}
	payload := map[string]any{
		"id":          rec.ID,
		"state":       outState,
		"told":        told,
		"text":        text,
		"reason":      reason,
		"would_ask":   wouldAsk,
		"duration_ms": durationMS,
		"cost_micros": res.CostMicros,
	}
	resultJSON, mErr := json.Marshal(payload)
	if mErr == nil {
		_ = o.store.FinishAutomationTest(context.WithoutCancel(ctx), rec.ID, outState, string(resultJSON), finished)
	}
	return encodeResult(payload)
}

func (o *Operations) draftAutomation(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in draftInput
	if err := decodeInput(call, &in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.Text) == "" {
		return operation.Result{}, usage("text must not be blank")
	}
	result := o.draftFromSentence(ctx, in.Text)
	return encodeResult(result)
}

func encodeResult(data any) (operation.Result, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return operation.Result{}, fault.Wrap(ErrorCodeInvalidArgument, "encode the operation result", err)
	}
	return operation.Result{Data: encoded}, nil
}

func (o *Operations) deleteJob(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in jobInput
	if err := decodeInput(call, &in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return operation.Result{}, usage("the job id must not be blank")
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		job, err := o.service.Get(ctx, in.ID)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if in.Undo && job.IsRemind() && job.IsOnce() {
			reminded, rErr := o.store.HasRemindedOccurrence(ctx, job.ID)
			if rErr == nil && (job.State == JobDone || reminded) {
				return operation.Result{}, operation.ModuleFailure[ErrorCode](
					fault.New(ErrorCodeReminderAlreadyFired, "reminder has already rung"))
			}
		}
		if err := o.service.SetState(ctx, in.ID, JobDeleted); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		o.notifyChanged(ctx, in.ID)
		return encodeResult(map[string]any{"id": in.ID, "state": JobDeleted})
	})
}

func (o *Operations) setState(state string) operation.Handler {
	return func(ctx context.Context, call *operation.Call) (operation.Result, error) {
		id, err := o.jobID(call)
		if err != nil {
			return operation.Result{}, err
		}
		return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			if err := o.service.SetState(ctx, id, state); err != nil {
				return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
			}
			o.notifyChanged(ctx, id)
			return encodeResult(map[string]any{"id": id, "state": state})
		})
	}
}

func (o *Operations) resume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	id, err := o.jobID(call)
	if err != nil {
		return operation.Result{}, err
	}
	cfg := o.currentConfig()
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.service.SetState(ctx, id, JobActive); err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		job, err := o.service.Get(ctx, id)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if err := StartNext(ctx, &NextRequest{
			Starter:         o.starter,
			Job:             &job,
			After:           o.now().UTC(),
			OwnerTimezone:   o.ownerTimezone(),
			DefaultTimezone: cfg.DefaultTimezone,
		}); err != nil && !isNoNextFire(err) {
			return operation.Result{}, err
		}
		o.notifyChanged(ctx, id)
		return encodeResult(map[string]any{"id": id, "state": JobActive})
	})
}

func (o *Operations) runNow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.starter == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "schedule starter must not be nil")
	}
	id, err := o.jobID(call)
	if err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		occurrence, err := o.service.RunNow(ctx, id, o.now().UTC())
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
		}
		if err := StartFire(ctx, &FireRequest{Starter: o.starter, JobID: occurrence.JobID, Instant: occurrence.ScheduledForUTC}); err != nil {
			return operation.Result{}, err
		}
		o.notifyChanged(ctx, id)
		return encodeResult(map[string]any{"id": id, "occurrence": occurrence.ID})
	})
}

type listedJob struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Mode        string   `json:"mode"`
	Schedule    string   `json:"schedule"`
	When        string   `json:"when"`
	Prompt      string   `json:"prompt"`
	Timezone    string   `json:"timezone"`
	State       string   `json:"state"`
	Context     string   `json:"context"`
	Access      string   `json:"access"`
	Tell        string   `json:"tell"`
	Places      []string `json:"places"`
	Version     int64    `json:"version"`
	Tainted     bool     `json:"tainted"`
	TaintSource string   `json:"taint_source"`
	NextFire    *string  `json:"next_fire"`
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	jobs, err := o.store.ListAllJobs(ctx)
	if err != nil {
		return operation.Result{}, err
	}
	now := o.now().UTC()
	cfg := o.currentConfig()
	ownerTZ := o.ownerTimezone()
	rows := make([]listedJob, 0, len(jobs))
	for i := range jobs {
		when := jobs[i].ParsedWhen()
		_, loc, locErr := ResolveJobLocation(&jobs[i], ownerTZ, cfg.DefaultTimezone)
		if locErr != nil {
			loc = time.UTC
		}
		row := listedJob{
			ID:          jobs[i].ID,
			Name:        jobs[i].Name,
			Mode:        jobs[i].EffectiveMode(),
			Schedule:    jobs[i].CronExpression,
			When:        FormatWhen(&when, loc, now),
			Prompt:      jobs[i].Prompt,
			Timezone:    jobs[i].Timezone,
			State:       jobs[i].State,
			Context:     listedContext(&jobs[i]),
			Access:      jobs[i].EffectiveAccess(),
			Tell:        jobs[i].EffectiveTell(),
			Places:      jobs[i].EffectivePlaces(),
			Version:     jobs[i].Version,
			Tainted:     jobs[i].Tainted,
			TaintSource: jobs[i].TaintSource,
		}
		if jobs[i].State == JobActive {
			if fire, _, err := NextFireForJob(&jobs[i], ownerTZ, cfg.DefaultTimezone, now); err == nil {
				next := fire.Format(time.RFC3339)
				row.NextFire = &next
			}
		}
		rows = append(rows, row)
	}
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	return encodeResult(map[string]any{"rows": rows})
}

func listedContext(job *Job) string {
	if job.WorkflowID != "" || job.TriggerMode == trigger.ModeDirectBroadcast || job.IsRemind() {
		return contextNone
	}
	return job.Context
}

type listedRun struct {
	ID           string `json:"id"`
	ScheduledFor string `json:"scheduled_for"`
	State        string `json:"state"`
	Turn         string `json:"turn"`
	Error        string `json:"error"`
	Summary      string `json:"summary,omitempty"`
	Told         bool   `json:"told"`
	Tainted      bool   `json:"tainted,omitempty"`
	CostMicros   int64  `json:"cost_micros,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

func (o *Operations) runs(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in jobInput
	if err := decodeInput(call, &in); err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return operation.Result{}, usage("the job id must not be blank")
	}
	items, err := o.store.Occurrences(ctx, in.ID, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	var outputs map[string]string
	if call.Caller.Surface != operation.SurfaceAgent && o.runOutputs != nil && len(items) > 0 {
		outputs, err = o.runOutputs.LookupRunOutputs(ctx, items)
		if err != nil {
			return operation.Result{}, err
		}
	}
	rows := make([]listedRun, 0, len(items))
	for i := range items {
		row := listedRun{
			ID:           items[i].ID,
			ScheduledFor: items[i].ScheduledForUTC.Format(time.RFC3339),
			State:        items[i].State,
			Turn:         items[i].TurnID,
			Error:        items[i].SafeErrorCode,
			Summary:      items[i].Summary,
			Told:         items[i].Told,
			Tainted:      items[i].Tainted,
			CostMicros:   items[i].CostMicros,
			DurationMS:   items[i].DurationMS,
		}
		if items[i].State != OccurrenceFired && !items[i].UpdatedAt.IsZero() {
			row.FinishedAt = items[i].UpdatedAt.UTC().Format(time.RFC3339)
		}
		if row.Summary == "" && outputs != nil {
			row.Summary = outputs[items[i].ID]
		}
		rows = append(rows, row)
	}
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	return encodeResult(map[string]any{"rows": rows})
}

func validateWorkflowInput(input json.RawMessage) error {
	if len(input) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	var parsed struct {
		Objective string `json:"objective"`
	}
	if err := decoder.Decode(&parsed); err != nil {
		return usage("input must be a JSON object with an optional objective")
	}
	return nil
}
