package schedule

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	JobActive     = "active"
	JobPaused     = "paused"
	JobDeleted    = "deleted"
	JobNeedsCheck = "needs_check"
	JobDone       = "done"
)

const (
	JobModeRun    = "run"
	JobModeRemind = "remind"
)

const (
	AccessLook = "look"
	AccessAsk  = "ask"
)

const (
	TellAlways  = "always"
	TellMatters = "matters"
)

const (
	PlaceApp = "app"
)

const (
	OverlapSkip     = "skip"
	OverlapQueueOne = "queue_one"
)

const (
	OccurrenceFired          = "fired"
	OccurrenceCompleted      = "completed"
	OccurrenceFailed         = "failed"
	OccurrenceExpired        = "expired"
	OccurrenceSkippedOverlap = "skipped_overlap"
	OccurrenceCancelled      = "cancelled"
	OccurrenceNoop           = "noop"
	OccurrenceScriptFailed   = "script_failed"
	OccurrenceMissed         = "missed"
	OccurrenceSkippedLimit   = "skipped_limit"
	OccurrenceReminded       = "reminded"
)

const (
	AnswerDone  = "done"
	AnswerLater = "later"
)

const (
	ContextFull    = "full"
	ContextWebOnly = "web_only"
)

const (
	legacyTaintLabel       = "content this conversation held before taint tracking"
	unknownTaintLabel      = "content from outside your control"
	maxTaintSourceSize     = 120
	maxNameRunes           = 128
	maxPromptBytes         = 1 << 16
	maxOriginRunes         = 256
	MaxReminderPromptRunes = 300
	MaxReminderSnoozes     = 12
	SnoozeDuration         = 10 * time.Minute
	ReminderAnswerWindow   = 24 * time.Hour
	ReminderRecoveryWindow = 24 * time.Hour
	MaxActiveSchedules     = 200
	MaxOpenReminders       = 500
	MaxPlacesPerJob        = 16
)

type TimezoneResolver interface {
	OwnerTimezone() string
}

type TimezoneFunc func() string

func (f TimezoneFunc) OwnerTimezone() string {
	if f == nil {
		return ""
	}
	return f()
}

type Job struct {
	ID                    string
	Name                  string
	CronExpression        string
	Timezone              string
	Prompt                string
	OriginChannel         string
	OriginDestination     string
	OverlapPolicy         string
	CatchUpGraceSeconds   int64
	State                 string
	Version               int64
	CreatedAt             time.Time
	UpdatedAt             time.Time
	WorkflowID            string
	WorkflowInput         string
	Context               string
	Tainted               bool
	TaintSource           string
	TriggerSkillID        string
	TriggerScript         string
	TriggerScriptSHA256   string
	TriggerMode           string
	TriggerTimeoutSeconds int
	TriggerAlertOnFailure bool
	WhenJSON              string
	Access                string
	Tell                  string
	Places                []string
	MaxCostMicros         int64
	Mode                  string
	Ring                  bool
	Private               bool
	SavedViewID           string
}

func (j *Job) EffectiveMode() string {
	if j == nil || j.Mode == "" {
		return JobModeRun
	}
	return j.Mode
}

func (j *Job) IsRemind() bool {
	return j != nil && j.EffectiveMode() == JobModeRemind
}

func (j *Job) EffectiveAccess() string {
	if j == nil || j.Access == "" {
		return AccessLook
	}
	return j.Access
}

func (j *Job) EffectiveTell() string {
	if j == nil || j.Tell == "" {
		if j != nil && j.EffectiveAccess() == AccessLook && !j.IsRemind() {
			return TellMatters
		}
		return TellAlways
	}
	return j.Tell
}

func (j *Job) EffectivePlaces() []string {
	if j == nil {
		return nil
	}
	if len(j.Places) > 0 {
		out := make([]string, len(j.Places))
		copy(out, j.Places)
		return out
	}
	if j.OriginChannel == PlaceApp || strings.TrimSpace(j.OriginDestination) == "" {
		return []string{PlaceApp}
	}
	return []string{j.OriginDestination}
}

func (j *Job) ParsedWhen() When {
	if j == nil {
		return When{}
	}
	if strings.TrimSpace(j.WhenJSON) != "" {
		if parsed, err := ParseWhenJSON(j.WhenJSON); err == nil && parsed.Kind != "" {
			if parsed.Kind == WhenCron && j.CronExpression != "" && parsed.Expr != j.CronExpression {
				return WhenFromCron(j.CronExpression)
			}
			return parsed
		}
	}
	return WhenFromCron(j.CronExpression)
}

func (j *Job) IsOnce() bool {
	if j == nil {
		return false
	}
	return j.ParsedWhen().Kind == WhenOnce
}

func (j *Job) HasTrigger() bool {
	return j != nil && j.TriggerSkillID != ""
}

func (j *Job) TriggerSpec() *trigger.Spec {
	if !j.HasTrigger() {
		return nil
	}
	mode := j.TriggerMode
	if mode == "" {
		mode = trigger.ModeLLMTurn
	}
	return &trigger.Spec{
		SkillID:        j.TriggerSkillID,
		Script:         j.TriggerScript,
		ScriptSHA256:   j.TriggerScriptSHA256,
		Mode:           mode,
		Timeout:        time.Duration(j.TriggerTimeoutSeconds) * time.Second,
		AlertOnFailure: j.TriggerAlertOnFailure,
	}
}

type JobSpec struct {
	Name                  string
	CronExpression        string
	When                  *When
	Timezone              string
	Prompt                string
	OriginChannel         string
	OriginDestination     string
	OverlapPolicy         string
	CatchUpGraceSeconds   int64
	WorkflowID            string
	WorkflowInput         string
	Context               string
	TaintSource           string
	TriggerSkillID        string
	TriggerScript         string
	TriggerScriptSHA256   string
	TriggerMode           string
	TriggerTimeoutSeconds int
	TriggerAlertOnFailure *bool
	Access                string
	Tell                  string
	Places                []string
	MaxCostMicros         int64
	Mode                  string
	Ring                  bool
	Private               bool
	SavedViewID           string
}

func (s *JobSpec) hasTrigger() bool {
	return s != nil && (s.TriggerSkillID != "" || s.TriggerScript != "" || s.TriggerScriptSHA256 != "" || s.TriggerMode != "")
}

func (s *JobSpec) alertOnFailure() bool {
	if s == nil || s.TriggerAlertOnFailure == nil {
		return true
	}
	return *s.TriggerAlertOnFailure
}

type JobEdit struct {
	Name                string
	CronExpression      string
	Timezone            string
	Prompt              string
	OriginChannel       string
	OriginDestination   string
	OverlapPolicy       string
	CatchUpGraceSeconds int64
}

type JobUpdate struct {
	// FromSavedView marks the one caller that may change a job owned by a saved view.
	FromSavedView       bool `json:"-"`
	Name                *string
	When                *When
	CronExpression      *string
	Timezone            *string
	Prompt              *string
	Access              *string
	Tell                *string
	Places              []string
	PlacesSet           bool
	MaxCostMicros       *int64
	ClearMaxCost        bool
	Ring                *bool
	OverlapPolicy       *string
	CatchUpGraceSeconds *int64
	Mode                string
}

type JobConfirmation struct {
	ExpectedVersion int64
	ExpectedState   string
	Context         string
}

type JobConfirmRequest struct {
	JobConfirmation
	ID string
	At time.Time
}

type Occurrence struct {
	ID              string
	JobID           string
	JobVersion      int64
	ScheduledForUTC time.Time
	State           string
	TurnID          string
	ResultEventID   string
	SafeErrorCode   string
	Told            bool
	Summary         string
	Tainted         bool
	CostMicros      int64
	DurationMS      int64
	SnoozeCount     int
	SnoozeUntil     time.Time
	Answer          string
	AnsweredAt      time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type OccurrenceSettlement struct {
	State         string
	TurnID        string
	ResultEventID string
	SafeErrorCode string
	Told          bool
	Summary       string
	Tainted       bool
	CostMicros    int64
	DurationMS    int64
}

type ReminderDelivery struct {
	ID           string
	OccurrenceID string
	Channel      string
	Account      string
	Destination  string
	MessageRef   string
	ClearedAt    time.Time
	CreatedAt    time.Time
}

type ReminderAnswerResult struct {
	Job              Job
	Occurrence       Occurrence
	SnoozeOccurrence *Occurrence
	SnoozeUntil      time.Time
}

type AutomationTest struct {
	ID         string
	OwnerID    string
	SpecJSON   string
	State      string
	ResultJSON string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type ScheduledFireOutcome int

const (
	ScheduledFireRecorded ScheduledFireOutcome = iota
	ScheduledFireSkippedOverlap
	ScheduledFireBusy
	ScheduledFireExisting
)

type ScheduledFireRequest struct {
	Occurrence    Occurrence
	OverlapPolicy string
}

type ScheduledFireResult struct {
	Occurrence         Occurrence
	Outcome            ScheduledFireOutcome
	ActiveOccurrenceID string
}

type JobStore interface {
	InsertJob(ctx context.Context, job *Job) error
	Job(ctx context.Context, id string) (Job, bool, error)
	EditJob(ctx context.Context, id string, edit *JobEdit, expectedVersion int64, now time.Time) (Job, error)
	ConfirmJob(ctx context.Context, req *JobConfirmRequest) (Job, error)
	SetJobState(ctx context.Context, id, state string, now time.Time) error
	RecordFire(ctx context.Context, occurrence *Occurrence) error
	OccurrenceByFire(ctx context.Context, jobID string, scheduledFor time.Time) (Occurrence, bool, error)
}

type Service struct {
	mu         sync.RWMutex
	jobs       JobStore
	tzResolver TimezoneResolver
	defaultTZ  string
}

func NewService(jobs JobStore) (*Service, error) {
	if jobs == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "job store must not be nil")
	}
	return &Service{jobs: jobs}, nil
}

func NewServiceWithTimezone(jobs JobStore, tzResolver TimezoneResolver, defaultTZ string) (*Service, error) {
	if jobs == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "job store must not be nil")
	}
	return &Service{jobs: jobs, tzResolver: tzResolver, defaultTZ: defaultTZ}, nil
}

func (s *Service) ownerTimezone() string {
	if s != nil && s.tzResolver != nil {
		return strings.TrimSpace(s.tzResolver.OwnerTimezone())
	}
	return ""
}

func (s *Service) defaultTimezone() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.defaultTZ
}

func (s *Service) UpdateDefaultTimezone(tz string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultTZ = tz
}

func newJobID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "job_" + hex.EncodeToString(raw[:]), nil
}

func newRandomID(prefix string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func normalizePlaces(places []string, originChannel, originDestination string) ([]string, error) {
	if len(places) == 0 {
		if originChannel == PlaceApp || strings.TrimSpace(originDestination) == "" {
			return []string{PlaceApp}, nil
		}
		return []string{strings.TrimSpace(originDestination)}, nil
	}
	if len(places) > MaxPlacesPerJob {
		return nil, Errorf(ErrorCodeInvalidArgument, "places cannot exceed %d entries", MaxPlacesPerJob)
	}
	out := make([]string, 0, len(places))
	for _, raw := range places {
		p := strings.TrimSpace(raw)
		if p == "" || len([]rune(p)) > maxOriginRunes {
			return nil, Errorf(ErrorCodeInvalidArgument, "place %q is not valid", raw)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{PlaceApp}, nil
	}
	return out, nil
}

func validAccess(v string) bool {
	return v == AccessLook || v == AccessAsk
}

func validTell(v string) bool {
	return v == TellAlways || v == TellMatters
}

func validMode(v string) bool {
	return v == JobModeRun || v == JobModeRemind
}

func validateJobSpec(spec *JobSpec) error {
	if spec == nil {
		return Errorf(ErrorCodeInvalidArgument, "job spec must not be nil")
	}
	if strings.TrimSpace(spec.Name) == "" || len([]rune(spec.Name)) > maxNameRunes {
		return Errorf(ErrorCodeInvalidArgument, "job name is not valid")
	}
	mode := cmp.Or(spec.Mode, JobModeRun)
	if !validMode(mode) {
		return Errorf(ErrorCodeInvalidArgument, "job mode must be run or remind")
	}
	if spec.When != nil {
		if err := ValidateStoredWhen(spec.When); err != nil {
			return err
		}
	} else {
		if _, err := ParseExpression(spec.CronExpression); err != nil {
			return err
		}
	}
	if spec.Timezone != "" {
		if _, err := time.LoadLocation(spec.Timezone); err != nil {
			return Errorf(ErrorCodeTimezoneInvalid, "timezone is not a valid IANA name")
		}
	}
	if mode == JobModeRemind {
		if spec.WorkflowID != "" || spec.hasTrigger() {
			return Errorf(ErrorCodeInvalidArgument, "a reminder cannot set workflow or trigger")
		}
		trimmed := strings.TrimSpace(spec.Prompt)
		if trimmed == "" || len([]rune(spec.Prompt)) > MaxReminderPromptRunes {
			return Errorf(ErrorCodeInvalidArgument, "reminder text must be between 1 and %d characters", MaxReminderPromptRunes)
		}
	} else {
		if err := validateJobTriggerSpec(spec); err != nil {
			return err
		}
		switch {
		case spec.TriggerMode == trigger.ModeDirectBroadcast:
			if spec.Prompt != "" || spec.WorkflowID != "" || spec.Context != "" {
				return Errorf(ErrorCodeInvalidArgument, "a direct_broadcast trigger job must not set prompt, context, or workflow")
			}
		case spec.WorkflowID != "":
			if spec.hasTrigger() {
				return Errorf(ErrorCodeInvalidArgument, "trigger is not supported with workflow jobs")
			}
			if spec.Prompt != "" {
				return Errorf(ErrorCodeInvalidArgument, "a job runs either a prompt or a workflow, not both")
			}
			if len(spec.WorkflowInput) > maxPromptBytes {
				return Errorf(ErrorCodeInvalidArgument, "job workflow input is not within bounds")
			}
			if spec.Context != "" {
				return Errorf(ErrorCodeInvalidArgument, "a workflow job has no context")
			}
		case strings.TrimSpace(spec.Prompt) == "" || len(spec.Prompt) > maxPromptBytes:
			return Errorf(ErrorCodeInvalidArgument, "job prompt is not within bounds")
		case spec.Context != "" && !validContext(spec.Context):
			return Errorf(ErrorCodeInvalidArgument, "a prompt job states its context as full or web_only")
		case spec.Context == "" && spec.When == nil:
			return Errorf(ErrorCodeInvalidArgument, "a prompt job states its context as full or web_only")
		}
	}
	if spec.Access != "" && !validAccess(spec.Access) {
		return Errorf(ErrorCodeInvalidArgument, "access must be look or ask")
	}
	if spec.Tell != "" && !validTell(spec.Tell) {
		return Errorf(ErrorCodeInvalidArgument, "tell must be always or matters")
	}
	if spec.MaxCostMicros < 0 {
		return Errorf(ErrorCodeInvalidArgument, "max_cost_micros must not be negative")
	}
	if len(spec.TaintSource) > maxTaintSourceSize {
		return Errorf(ErrorCodeInvalidArgument, "job taint source is too long")
	}
	if len(spec.Places) == 0 {
		if strings.TrimSpace(spec.OriginChannel) == "" || len([]rune(spec.OriginChannel)) > maxOriginRunes {
			return Errorf(ErrorCodeInvalidArgument, "job origin channel is not valid")
		}
		if strings.TrimSpace(spec.OriginDestination) == "" || len([]rune(spec.OriginDestination)) > maxOriginRunes {
			return Errorf(ErrorCodeInvalidArgument, "job origin destination is not valid")
		}
	} else {
		if _, err := normalizePlaces(spec.Places, spec.OriginChannel, spec.OriginDestination); err != nil {
			return err
		}
	}
	if spec.OverlapPolicy != "" && spec.OverlapPolicy != OverlapSkip && spec.OverlapPolicy != OverlapQueueOne {
		return Errorf(ErrorCodeInvalidArgument, "overlap policy is not valid")
	}
	if spec.CatchUpGraceSeconds < 0 {
		return Errorf(ErrorCodeInvalidArgument, "catch-up grace must not be negative")
	}
	return nil
}

func (s *Service) Create(ctx context.Context, spec *JobSpec) (Job, error) {
	if ctx == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := validateJobSpec(spec); err != nil {
		return Job{}, err
	}
	id, err := newJobID()
	if err != nil {
		return Job{}, Errorf(ErrorCodeUnavailable, "job identity is unavailable")
	}
	mode := cmp.Or(spec.Mode, JobModeRun)
	var whenVal When
	if spec.When != nil {
		whenVal = *spec.When
	} else {
		whenVal = WhenFromCron(spec.CronExpression)
	}
	whenJSON, err := EncodeWhenJSON(&whenVal)
	if err != nil {
		return Job{}, err
	}
	cronExpr := strings.TrimSpace(spec.CronExpression)
	if cronExpr == "" || whenVal.Kind != WhenCron {
		cronExpr = DeriveCronExpression(&whenVal)
	}
	originChannel := strings.TrimSpace(spec.OriginChannel)
	originDest := strings.TrimSpace(spec.OriginDestination)
	places, err := normalizePlaces(spec.Places, originChannel, originDest)
	if err != nil {
		return Job{}, err
	}
	if originChannel == "" {
		originChannel = PlaceApp
	}
	if originDest == "" {
		if places[0] == PlaceApp {
			originDest = "owner"
		} else {
			originDest = places[0]
		}
	}
	access := spec.Access
	if strings.TrimSpace(spec.SavedViewID) != "" {
		if access != "" && access != AccessLook {
			return Job{}, Errorf(ErrorCodeViewScheduleAccessLocked, "saved view schedules are locked to look access")
		}
		access = AccessLook
	}
	if access == "" {
		if mode == JobModeRemind || spec.When != nil {
			access = AccessLook
		} else {
			access = AccessAsk
		}
	}
	tell := spec.Tell
	if tell == "" {
		switch {
		case mode == JobModeRemind:
			tell = TellAlways
		case access == AccessLook && spec.When != nil:
			tell = TellMatters
		default:
			tell = TellAlways
		}
	}
	overlap := cmp.Or(spec.OverlapPolicy, OverlapSkip)
	state := JobActive
	if spec.TaintSource != "" {
		state = JobNeedsCheck
	}
	now := time.Now().UTC()
	job := &Job{
		ID: id, Name: spec.Name, CronExpression: cronExpr, Timezone: spec.Timezone,
		Prompt: spec.Prompt, OriginChannel: originChannel, OriginDestination: originDest,
		OverlapPolicy: overlap, CatchUpGraceSeconds: spec.CatchUpGraceSeconds,
		State: state, Version: 1, CreatedAt: now, UpdatedAt: now,
		WorkflowID: spec.WorkflowID, WorkflowInput: spec.WorkflowInput,
		Context: contextOf(spec), Tainted: spec.TaintSource != "", TaintSource: spec.TaintSource,
		TriggerSkillID: spec.TriggerSkillID, TriggerScript: spec.TriggerScript,
		TriggerScriptSHA256: spec.TriggerScriptSHA256, TriggerMode: spec.TriggerMode,
		TriggerTimeoutSeconds: spec.TriggerTimeoutSeconds, TriggerAlertOnFailure: spec.alertOnFailure(),
		WhenJSON: whenJSON, Access: access, Tell: tell, Places: places,
		MaxCostMicros: spec.MaxCostMicros, Mode: mode, Ring: spec.Ring, Private: spec.Private,
		SavedViewID: strings.TrimSpace(spec.SavedViewID),
	}
	if err := s.jobs.InsertJob(ctx, job); err != nil {
		return Job{}, err
	}
	return *job, nil
}

func validateJobTriggerSpec(spec *JobSpec) error {
	if !spec.hasTrigger() {
		if spec.TriggerTimeoutSeconds != 0 {
			return Errorf(ErrorCodeInvalidArgument, "trigger timeout requires a trigger")
		}
		return nil
	}
	if strings.TrimSpace(spec.TriggerSkillID) == "" || len(spec.TriggerSkillID) > 256 {
		return Errorf(ErrorCodeInvalidArgument, "trigger skill_id is not valid")
	}
	if err := trigger.ValidateScriptPath(spec.TriggerScript); err != nil {
		return Errorf(ErrorCodeInvalidArgument, "%s", err.Error())
	}
	if !trigger.ValidSHA256(spec.TriggerScriptSHA256) {
		return Errorf(ErrorCodeInvalidArgument, "trigger script_sha256 must be a 64-character lowercase hex digest")
	}
	if !trigger.ValidMode(spec.TriggerMode) {
		return Errorf(ErrorCodeInvalidArgument, "trigger mode must be llm_turn or direct_broadcast")
	}
	if spec.TriggerTimeoutSeconds < 0 || spec.TriggerTimeoutSeconds > int(trigger.MaxTimeout.Seconds()) {
		return Errorf(ErrorCodeInvalidArgument, "trigger timeout must be between 0 and 60 seconds")
	}
	return nil
}

func validContext(value string) bool {
	return value == ContextFull || value == ContextWebOnly
}

func promptContext(job *Job) string {
	if job.WorkflowID != "" || job.TriggerMode == trigger.ModeDirectBroadcast {
		return ""
	}
	return job.Context
}

func contextOf(spec *JobSpec) string {
	if spec.WorkflowID != "" || spec.TriggerMode == trigger.ModeDirectBroadcast || spec.Mode == JobModeRemind {
		return ContextFull
	}
	if spec.Context == "" {
		return ContextFull
	}
	return spec.Context
}

func (s *Service) Get(ctx context.Context, id string) (Job, error) {
	if ctx == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	stored, found, err := s.jobs.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if !found {
		return Job{}, Errorf(ErrorCodeJobNotFound, "schedule job not found")
	}
	return stored, nil
}

func (s *Service) Edit(ctx context.Context, id string, edit *JobEdit) (Job, error) {
	if ctx == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if edit == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "job edit must not be nil")
	}
	current, found, err := s.jobs.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if !found {
		return Job{}, Errorf(ErrorCodeJobNotFound, "schedule job not found")
	}
	if err := validateJobSpec(&JobSpec{
		Name: edit.Name, CronExpression: edit.CronExpression, Timezone: edit.Timezone,
		Prompt: edit.Prompt, OriginChannel: edit.OriginChannel, OriginDestination: edit.OriginDestination,
		OverlapPolicy: edit.OverlapPolicy, CatchUpGraceSeconds: edit.CatchUpGraceSeconds,
		WorkflowID: current.WorkflowID, WorkflowInput: current.WorkflowInput,
		Context: promptContext(&current), Mode: current.EffectiveMode(),
	}); err != nil {
		return Job{}, err
	}
	updated, err := s.jobs.EditJob(ctx, id, &JobEdit{
		Name: edit.Name, CronExpression: edit.CronExpression, Timezone: edit.Timezone,
		Prompt: edit.Prompt, OriginChannel: edit.OriginChannel, OriginDestination: edit.OriginDestination,
		OverlapPolicy: edit.OverlapPolicy, CatchUpGraceSeconds: edit.CatchUpGraceSeconds,
	}, current.Version, time.Now().UTC())
	if err != nil {
		return Job{}, err
	}
	return updated, nil
}

func (s *Service) Confirm(ctx context.Context, id string, confirm *JobConfirmation) (Job, error) {
	if ctx == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if confirm == nil {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "job confirmation must not be nil")
	}
	if confirm.Context != "" && !validContext(confirm.Context) {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "context must be full or web_only")
	}
	current, err := s.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if confirm.Context != "" && current.WorkflowID != "" {
		return Job{}, Errorf(ErrorCodeInvalidArgument, "a workflow job has no context")
	}
	return s.jobs.ConfirmJob(ctx, &JobConfirmRequest{JobConfirmation: *confirm, ID: id, At: time.Now().UTC()})
}

func (s *Service) SetState(ctx context.Context, id, state string) error {
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if !validJobState(state) {
		return Errorf(ErrorCodeJobStateInvalid, "job state is not valid")
	}
	return s.jobs.SetJobState(ctx, id, state, time.Now().UTC())
}

func (s *Service) NextFire(ctx context.Context, id string, after time.Time) (time.Time, error) {
	if ctx == nil {
		return time.Time{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	stored, found, err := s.jobs.Job(ctx, id)
	if err != nil {
		return time.Time{}, err
	}
	if !found {
		return time.Time{}, Errorf(ErrorCodeJobNotFound, "schedule job not found")
	}
	next, _, err := NextFireForJob(&stored, s.ownerTimezone(), s.defaultTimezone(), after)
	return next, err
}

func occurrenceID(jobID string, fire time.Time) string {
	return "cron-" + jobID + "-" + strings.ReplaceAll(fire.UTC().Format("20060102T150405"), ":", "")
}

func newManualOccurrence(jobID string, fire time.Time, version int64, now time.Time) (Occurrence, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Occurrence{}, Errorf(ErrorCodeUnavailable, "manual occurrence identity is unavailable")
	}
	nanos := int64(binary.BigEndian.Uint32(raw[:4])%999999999) + 1
	scheduledFor := fire.UTC().Add(time.Duration(nanos) * time.Nanosecond)
	id := occurrenceID(jobID, fire) + "-manual-" + hex.EncodeToString(raw[4:])
	return Occurrence{
		ID: id, JobID: jobID, JobVersion: version, ScheduledForUTC: scheduledFor,
		State: OccurrenceFired, Told: true, CreatedAt: now, UpdatedAt: now,
	}, nil
}

func (s *Service) RecordFire(ctx context.Context, jobID string, fire time.Time, version int64) (Occurrence, bool, error) {
	if ctx == nil {
		return Occurrence{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Occurrence{}, false, err
	}
	now := time.Now().UTC()
	id := occurrenceID(jobID, fire)
	err := s.jobs.RecordFire(ctx, &Occurrence{
		ID: id, JobID: jobID, JobVersion: version, ScheduledForUTC: fire.UTC(),
		State: OccurrenceFired, Told: true, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		if existing, found, findErr := s.jobs.OccurrenceByFire(ctx, jobID, fire.UTC()); findErr == nil && found {
			return existing, true, nil
		}
		return Occurrence{}, false, err
	}
	return Occurrence{
		ID: id, JobID: jobID, JobVersion: version, ScheduledForUTC: fire.UTC(),
		State: OccurrenceFired, Told: true, CreatedAt: now, UpdatedAt: now,
	}, false, nil
}

func (s *Service) RunNow(ctx context.Context, id string, now time.Time) (Occurrence, error) {
	if ctx == nil {
		return Occurrence{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Occurrence{}, err
	}
	stored, found, err := s.jobs.Job(ctx, id)
	if err != nil {
		return Occurrence{}, err
	}
	if !found {
		return Occurrence{}, Errorf(ErrorCodeJobNotFound, "schedule job not found")
	}
	if stored.State == JobDeleted {
		return Occurrence{}, Errorf(ErrorCodeJobStateInvalid, "deleted jobs do not fire")
	}
	if stored.State == JobNeedsCheck || stored.Tainted {
		return Occurrence{}, Errorf(ErrorCodeAutomationNeedsCheck, "automation needs owner confirmation before running")
	}
	base := now.UTC().Truncate(time.Second)
	for range 5 {
		candidate, err := newManualOccurrence(id, base, stored.Version, time.Now().UTC())
		if err != nil {
			return Occurrence{}, err
		}
		if err := s.jobs.RecordFire(ctx, &candidate); err != nil {
			if fault.HasCode(err, ErrorCodeOccurrenceConflict) {
				continue
			}
			return Occurrence{}, err
		}
		return candidate, nil
	}
	return Occurrence{}, Errorf(ErrorCodeUnavailable, "manual occurrence identity is unavailable")
}
func encodePlacesJSON(places []string) string {
	if len(places) == 0 {
		return `["app"]`
	}
	raw, err := json.Marshal(places)
	if err != nil {
		return `["app"]`
	}
	return string(raw)
}

func decodePlacesJSON(raw, originChannel, originDest string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		var places []string
		if err := json.Unmarshal([]byte(trimmed), &places); err == nil && len(places) > 0 {
			return places
		}
	}
	if originChannel == PlaceApp || strings.TrimSpace(originDest) == "" {
		return []string{PlaceApp}
	}
	return []string{originDest}
}
