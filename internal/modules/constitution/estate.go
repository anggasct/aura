package constitution

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/storage"
)

const (
	MinEstateWindowDays     = 14
	MaxEstateWindowDays     = 365
	DefaultEstateWindowDays = 60
	MaxEstateAwayDays       = 180
	MinEstatePeople         = 2
	MaxEstatePeople         = 10

	EstateShredDelay       = 7 * 24 * time.Hour
	EstateDestroyPhrase    = "DESTROY"
	EstateKeepAll          = "*"
	HaltReasonEstateNobody = "estate_dead_man_timeout"

	EstateDeliveryEmail  = "email"
	EstateDeliveryManual = "manual"

	NotifierStatusUnknown    = "unknown"
	NotifierStatusOK         = "ok"
	NotifierStatusError      = "error"
	NotifierStatusManualOnly = "manual_only"

	estateChallengeAttempts = 3
	estateChallengeSpacing  = 24 * time.Hour
	estateRenotifyInterval  = 7 * 24 * time.Hour
	estateHealthInterval    = 7 * 24 * time.Hour
	estateActivityDebounce  = time.Hour
	estateConfirmCodeLength = 6
	estateMaxNoticeRunes    = 2000
	estateMaxNameRunes      = 120
)

const estateConfirmAlphabet = "ABCDEFGHJKMNPQRSTVWXYZ23456789"

const estateNoticeClosing = "When you are ready, coordinate with the other people they chose and follow the instructions on the paper page they gave you."

// EstateKeep names one thing the owner wants the trusted people to receive.
// Everything that is not named is destroyed for good.
type EstateKeep struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type EstateArea struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
	Items int    `json:"items"`
	// Keepable is false for records nobody else can receive.
	Keepable bool `json:"keepable"`
	Kept     bool `json:"kept"`
}

type EstateDataPort interface {
	Areas(ctx context.Context, ownerID string) ([]EstateArea, error)
	Export(ctx context.Context, ownerID string, keep []EstateKeep, w io.Writer) error
	Destroy(ctx context.Context, ownerID string, keep []EstateKeep) (int, error)
}

type TrusteeMessage struct {
	To      string
	Subject string
	Body    string
}

type TrusteeNotifier interface {
	Configured() bool
	Send(ctx context.Context, message *TrusteeMessage) error
	Check(ctx context.Context) error
}

type EstateAlert struct {
	Key    string
	Title  string
	Body   string
	Urgent bool
}

type EstateOwnerNotifier interface {
	Alert(ctx context.Context, ownerID string, alert *EstateAlert) error
}

type EstatePersonInput struct {
	Name         string `json:"display_name"`
	DeliveryKind string `json:"delivery_kind"`
	Email        string `json:"delivery_target,omitempty"`
}

type EstateSetupRequest struct {
	People              []EstatePersonInput `json:"people"`
	ThresholdK          int                 `json:"threshold_k"`
	DeadManWindowDays   int                 `json:"dead_man_window_days"`
	Keep                []EstateKeep        `json:"keep"`
	KeepHomeSafetyRules *bool               `json:"keep_home_safety_rules,omitempty"`
	NoticeText          string              `json:"owner_notice_text,omitempty"`
	DestroyConfirmation string              `json:"destroy_confirmation,omitempty"`
}

// EstateShareIssued is returned once from setup and is never stored.
type EstateShareIssued struct {
	PersonID    string        `json:"person_id"`
	Name        string        `json:"display_name"`
	ConfirmCode string        `json:"confirm_code"`
	Share       ShareEnvelope `json:"share"`
}

type EstateSetupResult struct {
	ThresholdK   int                 `json:"threshold_k"`
	TotalN       int                 `json:"total_n"`
	PolicySHA256 string              `json:"policy_sha256"`
	Shares       []EstateShareIssued `json:"shares"`
}

type EstatePersonView struct {
	ID             string `json:"id"`
	Name           string `json:"display_name"`
	DeliveryKind   string `json:"delivery_kind"`
	Email          string `json:"delivery_target,omitempty"`
	ConfirmedAt    string `json:"confirmed_at,omitempty"`
	LastNotifiedAt string `json:"last_notified_at,omitempty"`
}

type EstateStatus struct {
	Configured      bool   `json:"configured"`
	State           string `json:"state"`
	LastCheckinAt   string `json:"last_checkin_at,omitempty"`
	AwayUntil       string `json:"away_until,omitempty"`
	ChallengeNonce  string `json:"challenge_nonce,omitempty"`
	StopsAt         string `json:"stops_at,omitempty"`
	StoppedSince    string `json:"stopped_since,omitempty"`
	OpenRequestedAt string `json:"open_requested_at,omitempty"`
	ShredDueAt      string `json:"shred_due_at,omitempty"`
}

type EstateOverview struct {
	EstateStatus
	ThresholdK          int                `json:"threshold_k,omitempty"`
	TotalN              int                `json:"total_n,omitempty"`
	DeadManWindowDays   int                `json:"dead_man_window_days,omitempty"`
	KeepHomeSafetyRules bool               `json:"keep_home_safety_rules"`
	NoticeText          string             `json:"owner_notice_text,omitempty"`
	People              []EstatePersonView `json:"people"`
	Areas               []EstateArea       `json:"areas"`
	MailReady           bool               `json:"mail_ready"`
	NotifierStatus      string             `json:"notifier_health_status"`
	NotifierCheckedAt   string             `json:"notifier_checked_at,omitempty"`
}

type DeadManEvaluation struct {
	State          string `json:"state"`
	ChallengeNonce string `json:"challenge_nonce,omitempty"`
	Halted         bool   `json:"halted"`
}

type EstateCheckinRequest struct {
	ChallengeNonce string `json:"challenge_nonce,omitempty"`
}

type EstateCheckinResult struct {
	OwnerID          string `json:"owner_id"`
	DeadManState     string `json:"dead_man_state"`
	LastCheckinAt    string `json:"last_checkin_at"`
	NextCheckinDueAt string `json:"next_checkin_due_at,omitempty"`
}

func estateStamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseEstateStamp(field, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, wrapError(ErrorCodeInternal, "corrupt estate "+field+" timestamp", err)
	}
	return t, nil
}

func (s *Service) graceDuration() time.Duration {
	hours := max(s.cfg.DeadManGraceHours, MinDeadManGraceHours)
	return time.Duration(hours) * time.Hour
}

func (s *Service) estateChanged(ownerID, action string) {
	if s.onEstateChange != nil {
		s.onEstateChange(ownerID, action)
	}
}

func (s *Service) alertOwner(ctx context.Context, ownerID string, alert *EstateAlert) {
	if s.ownerAlerts == nil {
		return
	}
	if err := s.ownerAlerts.Alert(ctx, ownerID, alert); err != nil {
		s.logger.WarnContext(ctx, "estate owner alert failed", "component", "constitution", "alert", alert.Key, "err", err)
	}
}

func normalizeEstateKeep(keep []EstateKeep) ([]EstateKeep, error) {
	out := make([]EstateKeep, 0, len(keep))
	for _, k := range keep {
		kind, id := strings.TrimSpace(k.Kind), strings.TrimSpace(k.ID)
		if !ValidResourceKind(kind) || id == "" {
			return nil, errorf(ErrorCodeInvalidArgument, "invalid keep entry %q %q", k.Kind, k.ID)
		}
		entry := EstateKeep{Kind: kind, ID: id}
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	slices.SortFunc(out, func(a, b EstateKeep) int {
		return strings.Compare(a.Kind+":"+a.ID, b.Kind+":"+b.ID)
	})
	return out, nil
}

func normalizeEstatePeople(people []EstatePersonInput) ([]EstatePersonInput, error) {
	if len(people) < MinEstatePeople || len(people) > MaxEstatePeople {
		return nil, errorf(ErrorCodeInvalidArgument, "choose between %d and %d people", MinEstatePeople, MaxEstatePeople)
	}
	out := make([]EstatePersonInput, 0, len(people))
	for _, p := range people {
		name := strings.TrimSpace(p.Name)
		if name == "" || utf8.RuneCountInString(name) > estateMaxNameRunes {
			return nil, errorf(ErrorCodeInvalidArgument, "every person needs a name of at most %d characters", estateMaxNameRunes)
		}
		entry := EstatePersonInput{Name: name, DeliveryKind: strings.TrimSpace(p.DeliveryKind)}
		switch entry.DeliveryKind {
		case EstateDeliveryManual:
		case EstateDeliveryEmail:
			addr, err := mail.ParseAddress(strings.TrimSpace(p.Email))
			if err != nil {
				return nil, errorf(ErrorCodeInvalidArgument, "the email address of %q is not valid", name)
			}
			entry.Email = addr.Address
		default:
			return nil, errorf(ErrorCodeInvalidArgument, "delivery_kind must be email or manual")
		}
		out = append(out, entry)
	}
	return out, nil
}

func newConfirmCode() (string, error) {
	raw := make([]byte, estateConfirmCodeLength)
	if _, err := rand.Read(raw); err != nil {
		return "", wrapError(ErrorCodeInternal, "generate confirmation code", err)
	}
	var b strings.Builder
	for _, v := range raw {
		b.WriteByte(estateConfirmAlphabet[int(v)%len(estateConfirmAlphabet)])
	}
	return b.String(), nil
}

func confirmCodeHash(personID, code string) string {
	return sha256Hex([]byte(personID + ":" + strings.ToUpper(strings.TrimSpace(code))))
}

func (s *Service) estateAreas(ctx context.Context, ownerID string, keep []EstateKeep) ([]EstateArea, error) {
	if s.estateData == nil {
		return []EstateArea{}, nil
	}
	areas, err := s.estateData.Areas(ctx, ownerID)
	if err != nil {
		return nil, wrapError(ErrorCodeInternal, "list estate areas", err)
	}
	for i := range areas {
		areas[i].Kept = slices.Contains(keep, EstateKeep{Kind: areas[i].Kind, ID: areas[i].ID})
	}
	return areas, nil
}

// SetupEstate replaces the estate policy and returns one share per person.
// The shares exist only in the returned value.
func (s *Service) SetupEstate(ctx context.Context, ownerID string, req *EstateSetupRequest) (EstateSetupResult, error) {
	res, version, err := s.setupEstate(ctx, ownerID, req)
	if err != nil {
		return EstateSetupResult{}, err
	}
	s.activateOnFirstSignedLimit(ctx, version)
	return res, nil
}

func (s *Service) setupEstate(ctx context.Context, ownerID string, req *EstateSetupRequest) (EstateSetupResult, int, error) {
	var none EstateSetupResult
	if strings.TrimSpace(ownerID) == "" || req == nil {
		return none, 0, errorf(ErrorCodeInvalidArgument, "owner_id and an estate setup request are required")
	}
	people, err := normalizeEstatePeople(req.People)
	if err != nil {
		return none, 0, err
	}
	total := len(people)
	if req.ThresholdK < 2 || req.ThresholdK > total {
		return none, 0, errorf(ErrorCodeInvalidArgument, "the number of people needed to open must be between 2 and %d", total)
	}
	window := req.DeadManWindowDays
	if window == 0 {
		window = DefaultEstateWindowDays
	}
	if window < MinEstateWindowDays || window > MaxEstateWindowDays {
		return none, 0, errorf(ErrorCodeInvalidArgument, "dead_man_window_days must be between %d and %d", MinEstateWindowDays, MaxEstateWindowDays)
	}
	notice := strings.TrimSpace(req.NoticeText)
	if utf8.RuneCountInString(notice) > estateMaxNoticeRunes {
		return none, 0, errorf(ErrorCodeInvalidArgument, "the note must be at most %d characters", estateMaxNoticeRunes)
	}
	keep, err := normalizeEstateKeep(req.Keep)
	if err != nil {
		return none, 0, err
	}
	areas, err := s.estateAreas(ctx, ownerID, keep)
	if err != nil {
		return none, 0, err
	}
	for _, k := range keep {
		if !slices.ContainsFunc(areas, func(a EstateArea) bool { return a.Keepable && a.Kind == k.Kind && a.ID == k.ID }) {
			return none, 0, errorf(ErrorCodeInvalidArgument, "there is nothing called %s %q to keep", k.Kind, k.ID)
		}
	}
	destroys := slices.ContainsFunc(areas, func(a EstateArea) bool { return !a.Kept })
	if destroys && req.DestroyConfirmation != EstateDestroyPhrase {
		return none, 0, errorf(ErrorCodeInvalidArgument, "type %s to confirm that everything you did not choose is destroyed for good", EstateDestroyPhrase)
	}

	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return none, 0, err
	}
	if head.Version == 0 {
		if _, err := s.SetConstitution(ctx, ownerID, &SetRequest{Document: normalizeDocument(&OwnerConstitution{})}); err != nil {
			return none, 0, err
		}
	}

	s.estateMu.Lock()
	defer s.estateMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	head, _, err = s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return none, 0, err
	}
	halted, _, err := s.haltState(ctx, ownerID)
	if err != nil {
		return none, 0, err
	}
	if halted {
		return none, 0, errorf(ErrorCodeHalted, "start Aura again before changing who gets your data")
	}

	preserve := []string{CircleSpouseFamily}
	shred := []string{CirclePrivateSelf, CircleTeamBusiness, CirclePublicLegacy}
	for _, c := range shred {
		if _, err := s.circleKey.EnsureCircleDEK(ownerID, c); err != nil {
			return none, 0, err
		}
	}
	kek := make([]byte, EstateKEKBytes)
	defer clear(kek)
	if _, err := rand.Read(kek); err != nil {
		return none, 0, wrapError(ErrorCodeInternal, "generate estate preserve KEK", err)
	}

	now := s.now().UTC()
	nowStr := estateStamp(now)
	keepHome := req.KeepHomeSafetyRules == nil || *req.KeepHomeSafetyRules
	rec := EstatePolicyRecord{
		OwnerID:              ownerID,
		ConstitutionVersion:  head.Version,
		ThresholdK:           req.ThresholdK,
		TotalN:               total,
		DeadManWindowDays:    window,
		DeadManState:         DeadManStateIdle,
		LastCheckinAt:        nowStr,
		PreserveCircles:      preserve,
		ShredCircles:         shred,
		Keep:                 keep,
		KeepHomeSafetyRules:  keepHome,
		OwnerNoticeText:      notice,
		PostMortemSimulation: PostMortemForbid,
		NotifierStatus:       NotifierStatusUnknown,
		UpdatedAt:            nowStr,
	}
	issued := make([]EstateShareIssued, total)
	records := make([]EstatePersonRecord, total)
	for i, p := range people {
		id := "heir-" + randomHex(8)
		code, err := newConfirmCode()
		if err != nil {
			return none, 0, err
		}
		records[i] = EstatePersonRecord{
			ID:                id,
			OwnerID:           ownerID,
			DisplayName:       p.Name,
			DeliveryKind:      p.DeliveryKind,
			DeliveryTarget:    p.Email,
			ShareIndex:        i + 1,
			ConfirmCodeSHA256: confirmCodeHash(id, code),
			CreatedAt:         nowStr,
		}
		issued[i] = EstateShareIssued{PersonID: id, Name: p.Name, ConfirmCode: code}
	}

	preHash, err := estatePolicyHash(&rec, records, "")
	if err != nil {
		return none, 0, err
	}
	rec.KeyCheckTagB64, err = ComputeKeyCheckTag(kek, ownerID, preHash)
	if err != nil {
		return none, 0, err
	}
	rec.PolicySHA256, err = estatePolicyHash(&rec, records, rec.KeyCheckTagB64)
	if err != nil {
		return none, 0, err
	}
	rawShares, err := ShamirSplit(kek, req.ThresholdK, total)
	if err != nil {
		return none, 0, err
	}
	defer func() {
		for i := range rawShares {
			clear(rawShares[i].Data)
		}
	}()
	for i, raw := range rawShares {
		env, err := EncodeShareEnvelope(rec.PolicySHA256, raw, req.ThresholdK, total)
		if err != nil {
			return none, 0, err
		}
		issued[i].Share = env
	}
	payload, err := EstatePolicySigningPayload(ownerID, head.Version, rec.PolicySHA256)
	if err != nil {
		return none, 0, err
	}
	rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, err = s.signBestEffort("", "", payload)
	if err != nil {
		return none, 0, err
	}
	if err := s.circleKey.WrapPreserveCircles(ownerID, kek, preserve); err != nil {
		return none, 0, err
	}
	if err := s.store.ReplaceEstate(ctx, &rec, records); err != nil {
		return none, 0, err
	}
	s.forgetActivity(ownerID)
	s.estateChanged(ownerID, "setup")
	return EstateSetupResult{ThresholdK: req.ThresholdK, TotalN: total, PolicySHA256: rec.PolicySHA256, Shares: issued}, head.Version, nil
}

// LoadVerifiedEstatePolicy returns the policy only when its hash and owner
// signature still match the stored people, choices and timer settings.
func (s *Service) LoadVerifiedEstatePolicy(ctx context.Context, ownerID string) (EstatePolicyRecord, error) {
	rec, _, err := s.loadVerifiedEstate(ctx, ownerID)
	return rec, err
}

func (s *Service) loadVerifiedEstate(ctx context.Context, ownerID string) (EstatePolicyRecord, []EstatePersonRecord, error) {
	rec, exists, err := s.store.GetEstatePolicy(ctx, ownerID)
	if err != nil {
		return EstatePolicyRecord{}, nil, err
	}
	if !exists {
		return EstatePolicyRecord{}, nil, errorf(ErrorCodeNotFound, "estate policy not configured for owner %q", ownerID)
	}
	people, err := s.store.ListEstatePeople(ctx, ownerID)
	if err != nil {
		return EstatePolicyRecord{}, nil, err
	}
	expected, err := estatePolicyHash(&rec, people, rec.KeyCheckTagB64)
	if err != nil {
		return EstatePolicyRecord{}, nil, err
	}
	if len(people) != rec.TotalN || expected != rec.PolicySHA256 {
		return EstatePolicyRecord{}, nil, errorf(ErrorCodeSignatureInvalid, "estate_policy hash mismatch (possible tampering)")
	}
	payload, err := EstatePolicySigningPayload(rec.OwnerID, rec.ConstitutionVersion, rec.PolicySHA256)
	if err != nil {
		return EstatePolicyRecord{}, nil, err
	}
	if err := s.verifyExplicitSignature(rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, payload); err != nil {
		return EstatePolicyRecord{}, nil, err
	}
	return rec, people, nil
}

func (s *Service) estateStatusOf(rec *EstatePolicyRecord) EstateStatus {
	out := EstateStatus{
		Configured:      true,
		State:           rec.DeadManState,
		LastCheckinAt:   rec.LastCheckinAt,
		AwayUntil:       rec.AwayUntil,
		OpenRequestedAt: rec.OpenRequestedAt,
		ShredDueAt:      rec.ShredDueAt,
	}
	if rec.DeadManState == DeadManStateChallengePending {
		out.ChallengeNonce = rec.ChallengeNonce
		if start, err := time.Parse(time.RFC3339, rec.GraceStartedAt); err == nil {
			out.StopsAt = estateStamp(start.Add(s.graceDuration()))
		}
	}
	switch rec.DeadManState {
	case DeadManStateHaltedAwaitingQuorum, DeadManStateOpenPendingShred, DeadManStateErasing:
		out.StoppedSince = rec.StoppedAt
	}
	return out
}

// EstateState is the part of the estate every owner device may see.
func (s *Service) EstateState(ctx context.Context, ownerID string) (EstateStatus, error) {
	rec, _, err := s.loadVerifiedEstate(ctx, ownerID)
	if IsCode(err, ErrorCodeNotFound) {
		return EstateStatus{State: DeadManStateIdle}, nil
	}
	if err != nil {
		return EstateStatus{}, err
	}
	return s.estateStatusOf(&rec), nil
}

func (s *Service) EstateOverview(ctx context.Context, ownerID string) (EstateOverview, error) {
	out := EstateOverview{
		EstateStatus:        EstateStatus{State: DeadManStateIdle},
		KeepHomeSafetyRules: true,
		People:              []EstatePersonView{},
		NotifierStatus:      NotifierStatusUnknown,
		MailReady:           s.trustees != nil && s.trustees.Configured(),
	}
	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	switch {
	case IsCode(err, ErrorCodeNotFound):
	case err != nil:
		return EstateOverview{}, err
	default:
		out.EstateStatus = s.estateStatusOf(&rec)
		out.ThresholdK, out.TotalN = rec.ThresholdK, rec.TotalN
		out.DeadManWindowDays = rec.DeadManWindowDays
		out.KeepHomeSafetyRules = rec.KeepHomeSafetyRules
		out.NoticeText = rec.OwnerNoticeText
		out.NotifierStatus, out.NotifierCheckedAt = rec.NotifierStatus, rec.NotifierCheckedAt
		for i := range people {
			p := &people[i]
			out.People = append(out.People, EstatePersonView{
				ID: p.ID, Name: p.DisplayName, DeliveryKind: p.DeliveryKind, Email: p.DeliveryTarget,
				ConfirmedAt: p.ConfirmedAt, LastNotifiedAt: p.LastNotifiedAt,
			})
		}
	}
	out.Areas, err = s.estateAreas(ctx, ownerID, rec.Keep)
	if err != nil {
		return EstateOverview{}, err
	}
	return out, nil
}

func (s *Service) estatePerson(ctx context.Context, ownerID, personID string) (EstatePersonRecord, error) {
	_, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if err != nil {
		return EstatePersonRecord{}, err
	}
	for i := range people {
		if people[i].ID == personID {
			return people[i], nil
		}
	}
	return EstatePersonRecord{}, errorf(ErrorCodeNotFound, "person not found")
}

func (s *Service) ConfirmEstatePerson(ctx context.Context, ownerID, personID, code string) error {
	person, err := s.estatePerson(ctx, ownerID, personID)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(confirmCodeHash(person.ID, code)), []byte(person.ConfirmCodeSHA256)) != 1 {
		return errorf(ErrorCodeInvalidArgument, "that code does not match the page given to %s", person.DisplayName)
	}
	if err := s.store.MarkEstatePersonConfirmed(ctx, ownerID, person.ID, estateStamp(s.now())); err != nil {
		return err
	}
	s.estateChanged(ownerID, "person_confirmed")
	return nil
}

func (s *Service) sendToPerson(ctx context.Context, person *EstatePersonRecord, subject, body string) error {
	if s.trustees == nil || !s.trustees.Configured() {
		return errorf(ErrorCodeUnavailable, "no mail account is set up for messages to your people")
	}
	if person.DeliveryKind != EstateDeliveryEmail {
		return errorf(ErrorCodeConflict, "you chose to tell %s yourself", person.DisplayName)
	}
	if err := s.trustees.Send(ctx, &TrusteeMessage{To: person.DeliveryTarget, Subject: subject, Body: body}); err != nil {
		return wrapError(ErrorCodeUnavailable, "the message could not be sent", err)
	}
	return nil
}

func estateNoticeBody(note string) string {
	if strings.TrimSpace(note) == "" {
		return estateNoticeClosing
	}
	return strings.TrimSpace(note) + "\n\n" + estateNoticeClosing
}

func (s *Service) RemindEstatePerson(ctx context.Context, ownerID, personID string) error {
	person, err := s.estatePerson(ctx, ownerID, personID)
	if err != nil {
		return err
	}
	return s.sendToPerson(ctx, &person, "Please confirm the page you were given",
		"Someone who trusts you gave you a paper page and has not heard that it arrived. When you next talk to them, tell them the short code printed on it.")
}

// SendEstateTestNotice sends the notice people would receive, marked as a test.
func (s *Service) SendEstateTestNotice(ctx context.Context, ownerID string) (int, error) {
	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if err != nil {
		return 0, err
	}
	sent := 0
	for i := range people {
		if people[i].DeliveryKind != EstateDeliveryEmail {
			continue
		}
		if err := s.sendToPerson(ctx, &people[i], "[Test message] A message from someone who trusts you",
			"[Test message] Nothing has happened. This is what you would receive:\n\n"+estateNoticeBody(rec.OwnerNoticeText)); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func (s *Service) combineEstateShares(rec *EstatePolicyRecord, people []EstatePersonRecord, shares []ShareEnvelope) ([]byte, error) {
	if len(shares) < rec.ThresholdK || len(shares) > rec.TotalN {
		return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
	}
	raw := make([]RawShare, 0, len(shares))
	defer func() {
		for i := range raw {
			clear(raw[i].Data)
		}
	}()
	seen := make(map[byte]struct{}, len(shares))
	for i := range shares {
		share, err := DecodeAndVerifyShareEnvelope(&shares[i], rec.PolicySHA256, rec.ThresholdK, rec.TotalN)
		if err != nil {
			return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
		}
		if _, dup := seen[share.Index]; dup {
			clear(share.Data)
			return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
		}
		seen[share.Index] = struct{}{}
		raw = append(raw, share)
	}
	kek, err := ShamirCombine(raw, rec.ThresholdK)
	if err != nil {
		return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
	}
	preHash, err := estatePolicyHash(rec, people, "")
	if err != nil {
		clear(kek)
		return nil, err
	}
	if err := VerifyKeyCheckTag(kek, rec.OwnerID, preHash, rec.KeyCheckTagB64); err != nil {
		clear(kek)
		return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
	}
	for _, circle := range rec.PreserveCircles {
		dek, err := s.circleKey.UnwrapCircleDEK(rec.OwnerID, circle, kek)
		if err != nil {
			clear(kek)
			return nil, errorf(ErrorCodeEstateQuorumError, "these parts do not open it")
		}
		clear(dek)
	}
	return kek, nil
}

// VerifyEstateShares checks parts without opening or destroying anything.
func (s *Service) VerifyEstateShares(ctx context.Context, ownerID string, shares []ShareEnvelope) error {
	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if err != nil {
		return err
	}
	kek, err := s.combineEstateShares(&rec, people, shares)
	if err != nil {
		return err
	}
	clear(kek)
	return nil
}

func (s *Service) exportEstate(ctx context.Context, rec *EstatePolicyRecord, deliver func(r io.Reader, size int64) error) error {
	if s.estateData == nil {
		return errorf(ErrorCodeUnavailable, "the data cannot be exported on this server")
	}
	file, err := os.CreateTemp(s.estateDir, "estate-open-*.tar")
	if err != nil {
		return wrapError(ErrorCodeInternal, "create export file", err)
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	if err := s.estateData.Export(ctx, rec.OwnerID, rec.Keep, file); err != nil {
		return wrapError(ErrorCodeInternal, "export the chosen data", err)
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return wrapError(ErrorCodeInternal, "measure export file", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return wrapError(ErrorCodeInternal, "rewind export file", err)
	}
	return deliver(file, size)
}

// OpenEstate hands the chosen data to the people holding enough parts. It works
// only while Aura is stopped because the owner stayed away, and starts the
// waiting period before everything else is destroyed once the data was delivered.
func (s *Service) OpenEstate(ctx context.Context, ownerID string, shares []ShareEnvelope, deliver func(r io.Reader, size int64) error) error {
	s.estateMu.Lock()
	defer s.estateMu.Unlock()
	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if IsCode(err, ErrorCodeNotFound) {
		return errorf(ErrorCodeEstateNotOpenable, "there is nothing to open")
	}
	if err != nil {
		return err
	}
	halted, _, err := s.haltState(ctx, ownerID)
	if err != nil {
		return err
	}
	if rec.DeadManState != DeadManStateHaltedAwaitingQuorum || !halted {
		return errorf(ErrorCodeEstateNotOpenable, "there is nothing to open")
	}
	kek, err := s.combineEstateShares(&rec, people, shares)
	if err != nil {
		return err
	}
	clear(kek)
	if err := s.exportEstate(ctx, &rec, deliver); err != nil {
		return err
	}
	now := s.now().UTC()
	rec.DeadManState = DeadManStateOpenPendingShred
	rec.OpenRequestedAt = estateStamp(now)
	rec.ShredDueAt = estateStamp(now.Add(EstateShredDelay))
	rec.UpdatedAt = estateStamp(now)
	moved, err := s.store.TransitionEstate(context.WithoutCancel(ctx), &rec, DeadManStateHaltedAwaitingQuorum)
	if err != nil {
		return err
	}
	if moved {
		if err := s.recordEstateWarning(&rec, now, false); err != nil {
			s.logger.WarnContext(ctx, "record estate warning failed", "component", "constitution", "err", err)
		}
		s.alertOwner(context.WithoutCancel(ctx), ownerID, openingAlert(&rec, now))
		s.estateChanged(ownerID, "open_pending_shred")
	}
	return nil
}

// OpenEstateOffline exports the chosen data from a restored copy. It never
// changes or destroys anything.
func (s *Service) OpenEstateOffline(ctx context.Context, ownerID string, shares []ShareEnvelope, w io.Writer) error {
	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if err != nil {
		return err
	}
	kek, err := s.combineEstateShares(&rec, people, shares)
	if err != nil {
		return err
	}
	clear(kek)
	return s.exportEstate(ctx, &rec, func(r io.Reader, _ int64) error {
		_, err := io.Copy(w, r)
		return err
	})
}

func openingAlert(rec *EstatePolicyRecord, now time.Time) *EstateAlert {
	return &EstateAlert{
		Key:    "estate-opening-" + rec.OpenRequestedAt + "-" + rec.ShredDueAt + "-" + now.UTC().Format(time.DateOnly),
		Title:  "Your people opened your data",
		Body:   "Everything you did not choose for them is destroyed for good at " + rec.ShredDueAt + ". Start Aura again to stop it.",
		Urgent: true,
	}
}

func challengeAlert(rec *EstatePolicyRecord, stopsAt time.Time) *EstateAlert {
	return &EstateAlert{
		Key:    fmt.Sprintf("estate-challenge-%s-%d", rec.ChallengeNonce, rec.ChallengeAttempts),
		Title:  "Are you there?",
		Body:   "Open the Aura phone app and tap \"I'm here\". Without an answer Aura stops at " + estateStamp(stopsAt) + " at the earliest and writes to the people you chose.",
		Urgent: true,
	}
}

// EvaluateDeadManSwitch moves the estate forward. Every step is decided from
// stored times, so it can run at any interval and after any restart.
func (s *Service) EvaluateDeadManSwitch(ctx context.Context, ownerID string) (DeadManEvaluation, error) {
	s.estateMu.Lock()
	defer s.estateMu.Unlock()

	rec, people, err := s.loadVerifiedEstate(ctx, ownerID)
	if err != nil {
		return DeadManEvaluation{}, err
	}
	s.probeEstateNotifier(ctx, &rec, people)

	switch rec.DeadManState {
	case DeadManStateIdle:
		err = s.startChallenge(ctx, &rec)
	case DeadManStateChallengePending:
		err = s.advanceChallenge(ctx, &rec)
	case DeadManStateHaltedAwaitingQuorum, DeadManStateOpenPendingShred, DeadManStateErasing:
		halted, _, hErr := s.haltState(ctx, ownerID)
		if hErr != nil {
			return DeadManEvaluation{}, hErr
		}
		switch {
		case !halted:
			if rec.DeadManState == DeadManStateErasing {
				err = s.releaseErasing(ctx, &rec)
			}
			if err == nil {
				err = s.store.ResetEstateAfterResume(ctx, ownerID, estateStamp(s.now()))
			}
			if err == nil {
				s.removeEstateWarning(ctx)
				s.estateChanged(ownerID, "resumed")
			}
		case rec.DeadManState == DeadManStateOpenPendingShred:
			err = s.advanceShred(ctx, &rec)
		case rec.DeadManState == DeadManStateErasing:
			err = s.resumeErasing(ctx, &rec)
		}
	}
	if err != nil {
		return DeadManEvaluation{}, err
	}

	current, _, err := s.store.GetEstatePolicy(ctx, ownerID)
	if err != nil {
		return DeadManEvaluation{}, err
	}
	out := DeadManEvaluation{State: current.DeadManState}
	switch current.DeadManState {
	case DeadManStateChallengePending:
		out.ChallengeNonce = current.ChallengeNonce
	case DeadManStateHaltedAwaitingQuorum:
		out.Halted = true
		s.notifyEstatePeople(ctx, &current, people)
	case DeadManStateOpenPendingShred, DeadManStateErasing, DeadManStateActivated:
		out.Halted = true
	}
	return out, nil
}

func (s *Service) startChallenge(ctx context.Context, rec *EstatePolicyRecord) error {
	since, err := parseEstateStamp("last_checkin_at", rec.LastCheckinAt)
	if err != nil {
		return err
	}
	if rec.AwayUntil != "" {
		away, err := parseEstateStamp("away_until", rec.AwayUntil)
		if err != nil {
			return err
		}
		if away.After(since) {
			since = away
		}
	}
	now := s.now().UTC()
	if now.Sub(since) < time.Duration(rec.DeadManWindowDays)*24*time.Hour {
		return nil
	}
	rec.DeadManState = DeadManStateChallengePending
	rec.ChallengeNonce = randomHex(12)
	rec.GraceStartedAt = estateStamp(now)
	rec.ChallengeAttempts = 1
	rec.NextChallengeAt = estateStamp(now.Add(estateChallengeSpacing))
	rec.UpdatedAt = estateStamp(now)
	moved, err := s.store.TransitionEstate(ctx, rec, DeadManStateIdle)
	if err != nil || !moved {
		return err
	}
	s.alertOwner(ctx, rec.OwnerID, challengeAlert(rec, now.Add(s.graceDuration())))
	s.estateChanged(rec.OwnerID, DeadManStateChallengePending)
	return nil
}

// advanceChallenge sends every question before it stops Aura, also after the
// server was off for longer than the grace period.
func (s *Service) advanceChallenge(ctx context.Context, rec *EstatePolicyRecord) error {
	start, err := parseEstateStamp("grace_started_at", rec.GraceStartedAt)
	if err != nil {
		return err
	}
	next, err := parseEstateStamp("next_challenge_at", rec.NextChallengeAt)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if now.Before(next) {
		return nil
	}
	if rec.ChallengeAttempts < estateChallengeAttempts {
		rec.ChallengeAttempts++
		rec.NextChallengeAt = estateStamp(now.Add(estateChallengeSpacing))
		rec.UpdatedAt = estateStamp(now)
		moved, err := s.store.TransitionEstate(ctx, rec, DeadManStateChallengePending)
		if err != nil || !moved {
			return err
		}
		s.alertOwner(ctx, rec.OwnerID, challengeAlert(rec, start.Add(s.graceDuration())))
		return nil
	}
	if now.Sub(start) < s.graceDuration() {
		return nil
	}
	return s.stopForAbsence(ctx, rec.OwnerID, rec.ChallengeNonce)
}

func (s *Service) stopForAbsence(ctx context.Context, ownerID, nonce string) error {
	s.mu.Lock()
	rec, exists, err := s.store.GetEstatePolicy(ctx, ownerID)
	if err != nil || !exists || rec.DeadManState != DeadManStateChallengePending || rec.ChallengeNonce != nonce {
		s.mu.Unlock()
		return err
	}
	halt, signerKeyID, err := s.haltLocked(ctx, ownerID, &HaltRequest{Reason: HaltReasonEstateNobody})
	if err != nil {
		s.mu.Unlock()
		return err
	}
	now := estateStamp(s.now())
	rec.DeadManState = DeadManStateHaltedAwaitingQuorum
	rec.StoppedAt = now
	rec.UpdatedAt = now
	_, err = s.store.TransitionEstate(ctx, &rec, DeadManStateChallengePending)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.SyncHaltAnchor(ownerID, halt.EventID, halt.Seq, HaltEventHalt, signerKeyID); err != nil {
		return err
	}
	s.CancelInFlightPostHalt(ctx, ownerID, halt.Reason, &halt)
	s.alertOwner(ctx, ownerID, &EstateAlert{
		Key:    "estate-stopped-" + halt.EventID,
		Title:  "Aura stopped because you did not answer",
		Body:   "The people you chose are being told. Start Aura again with your fingerprint if you are there.",
		Urgent: true,
	})
	s.estateChanged(ownerID, DeadManStateHaltedAwaitingQuorum)
	s.notifyChange(ctx)
	return nil
}

func (s *Service) notifyEstatePeople(ctx context.Context, rec *EstatePolicyRecord, people []EstatePersonRecord) {
	now := s.now().UTC()
	for i := range people {
		p := &people[i]
		if p.DeliveryKind != EstateDeliveryEmail {
			continue
		}
		if last, err := time.Parse(time.RFC3339, p.LastNotifiedAt); err == nil && now.Sub(last) < estateRenotifyInterval {
			continue
		}
		if err := s.sendToPerson(ctx, p, "A message from someone who trusts you", estateNoticeBody(rec.OwnerNoticeText)); err != nil {
			s.logger.WarnContext(ctx, "estate notice failed", "component", "constitution", "person_id", p.ID, "err", err)
			s.alertOwner(ctx, rec.OwnerID, &EstateAlert{
				Key:    "estate-notice-failed-" + p.ID + "-" + now.Format(time.DateOnly),
				Title:  "One of your people could not be told",
				Body:   "The message to " + p.DisplayName + " was not sent. Aura tries again.",
				Urgent: true,
			})
			continue
		}
		if err := s.store.MarkEstatePersonNotified(ctx, rec.OwnerID, p.ID, estateStamp(now)); err != nil {
			s.logger.WarnContext(ctx, "record estate notice failed", "component", "constitution", "err", err)
		}
	}
}

// advanceShred erases only after the owner was warned without a long break, so
// a server that was off, or data restored from a backup, gives notice again.
func (s *Service) advanceShred(ctx context.Context, rec *EstatePolicyRecord) error {
	requested, err := parseEstateStamp("open_requested_at", rec.OpenRequestedAt)
	if err != nil {
		return err
	}
	due, err := parseEstateStamp("shred_due_at", rec.ShredDueAt)
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if due.Sub(requested) < EstateShredDelay {
		return errorf(ErrorCodeSignatureInvalid, "estate waiting period is shorter than allowed (possible tampering)")
	}
	last, warned := s.lastEstateWarning(rec, now)
	if warned && !now.Before(due) {
		return s.claimAndErase(ctx, rec, last)
	}
	if floor := now.Add(estateLateNotice); !warned && due.Before(floor) {
		rec.ShredDueAt = estateStamp(floor)
		rec.UpdatedAt = estateStamp(now)
		moved, err := s.store.TransitionEstate(ctx, rec, DeadManStateOpenPendingShred)
		if err != nil || !moved {
			return err
		}
	}
	if warned && now.Sub(last) < estateWarningEvery {
		return nil
	}
	// Recorded first: a warning that cannot be recorded would repeat on every
	// run, and without the record nothing is erased anyway.
	if err := s.recordEstateWarning(rec, now, false); err != nil {
		return err
	}
	s.alertOwner(ctx, rec.OwnerID, openingAlert(rec, now))
	return nil
}

// lockErasure is held by the process that is erasing. A claim whose lock is
// free was left behind by a process that stopped.
func (s *Service) lockErasure(ctx context.Context) (unlock func(), err error) {
	lock, err := storage.TryAcquireFileLock(s.estateDir, estateErasingLockFile)
	if err != nil {
		return nil, err
	}
	return func() {
		if err := lock.Release(); err != nil {
			s.logger.WarnContext(context.WithoutCancel(ctx), "release estate erasure lock failed", "component", "constitution", "err", err)
		}
	}, nil
}

func (s *Service) claimAndErase(ctx context.Context, rec *EstatePolicyRecord, warnedAt time.Time) error {
	unlock, err := s.lockErasure(ctx)
	if err != nil {
		return wrapError(ErrorCodeConflict, "another process is erasing the data", err)
	}
	defer unlock()
	// Data restored from the wait, after erasing began, must not count as warned.
	if err := s.recordEstateWarning(rec, warnedAt, true); err != nil {
		return err
	}
	rec.DeadManState = DeadManStateErasing
	rec.UpdatedAt = estateStamp(s.now())
	moved, err := s.store.TransitionEstate(ctx, rec, DeadManStateOpenPendingShred)
	if err != nil || !moved {
		return err
	}
	return s.erase(ctx, rec)
}

// resumeErasing deals with a claim left by a process that stopped half way. It
// finishes only if the owner was warned lately; otherwise notice starts over.
func (s *Service) resumeErasing(ctx context.Context, rec *EstatePolicyRecord) error {
	unlock, err := s.lockErasure(ctx)
	if err != nil {
		return nil // another process is doing the erasing
	}
	if _, warned := s.lastEstateWarning(rec, s.now().UTC()); warned {
		defer unlock()
		return s.erase(ctx, rec)
	}
	err = s.releaseErasing(ctx, rec)
	unlock()
	if err != nil {
		return err
	}
	return s.advanceShred(ctx, rec)
}

// releaseStaleErasing lets the owner take back a claim nobody is working on.
func (s *Service) releaseStaleErasing(ctx context.Context, ownerID string) error {
	rec, configured, err := s.store.GetEstatePolicy(ctx, ownerID)
	if err != nil || !configured || rec.DeadManState != DeadManStateErasing {
		return err
	}
	unlock, err := s.lockErasure(ctx)
	if err != nil {
		return nil // the erasure is running, the caller refuses
	}
	defer unlock()
	return s.releaseErasing(ctx, &rec)
}

func (s *Service) releaseErasing(ctx context.Context, rec *EstatePolicyRecord) error {
	rec.DeadManState = DeadManStateOpenPendingShred
	rec.UpdatedAt = estateStamp(s.now())
	_, err := s.store.TransitionEstate(context.WithoutCancel(ctx), rec, DeadManStateErasing)
	return err
}

// erase runs under the erasing claim. A failure gives the claim back, so the
// owner is never locked out by an erasure that keeps failing, and drops the
// warning record, so the next try comes after fresh notice.
func (s *Service) erase(ctx context.Context, rec *EstatePolicyRecord) error {
	destroyed, err := s.destroyUnchosen(ctx, rec)
	if err != nil {
		s.alertOwner(ctx, rec.OwnerID, &EstateAlert{
			Key:    "estate-erase-failed-" + s.now().UTC().Format(time.DateOnly),
			Title:  "Erasing stopped part way",
			Body:   "Some data you did not choose may already be gone. Start Aura again to keep the rest. Otherwise Aura warns you and tries again.",
			Urgent: true,
		})
		s.removeEstateWarning(ctx)
		return errors.Join(err, s.releaseErasing(ctx, rec))
	}
	rec.DeadManState = DeadManStateActivated
	rec.UpdatedAt = estateStamp(s.now())
	moved, err := s.store.TransitionEstate(context.WithoutCancel(ctx), rec, DeadManStateErasing)
	if err != nil || !moved {
		return err
	}
	s.removeEstateWarning(ctx)
	s.logger.WarnContext(ctx, "estate data destroyed", "component", "constitution", "items", destroyed)
	s.estateChanged(rec.OwnerID, DeadManStateActivated)
	return nil
}

func (s *Service) destroyUnchosen(ctx context.Context, rec *EstatePolicyRecord) (int, error) {
	if s.estateData == nil {
		return 0, errorf(ErrorCodeUnavailable, "the data cannot be destroyed on this server")
	}
	destroyed, err := s.estateData.Destroy(ctx, rec.OwnerID, rec.Keep)
	if err != nil {
		return 0, wrapError(ErrorCodeInternal, "destroy the data not chosen for your people", err)
	}
	if _, err := s.circleKey.ShredCircles(rec.OwnerID, rec.ShredCircles); err != nil {
		return 0, wrapError(ErrorCodeInternal, "shred estate circle DEKs", err)
	}
	return destroyed, nil
}

// The warning record stays out of backups on purpose: restored data must not
// count as data whose owner was already warned.
// It is removed whenever a countdown ends, so a restore that brings the
// countdown back starts with notice.
const (
	estateWarningFile     = "estate-warnings.json"
	estateErasingLockFile = "estate-erasing.lock"
	estateWarningEvery    = 24 * time.Hour
	estateWarningGap      = 48 * time.Hour
	estateLateNotice      = 72 * time.Hour
)

type estateWarning struct {
	OpenRequestedAt string `json:"open_requested_at"`
	ShredDueAt      string `json:"shred_due_at"`
	LastWarnedAt    string `json:"last_warned_at"`
	Erasing         bool   `json:"erasing"`
}

// lastEstateWarning reports when the owner was last warned about this
// countdown, and whether that is recent enough to count.
func (s *Service) lastEstateWarning(rec *EstatePolicyRecord, now time.Time) (time.Time, bool) {
	warning, found := s.readEstateWarning()
	last, err := time.Parse(time.RFC3339, warning.LastWarnedAt)
	// Data brought back from a backup differs from what was last warned about.
	if !found || err != nil || warning.OpenRequestedAt != rec.OpenRequestedAt || warning.ShredDueAt != rec.ShredDueAt ||
		warning.Erasing != (rec.DeadManState == DeadManStateErasing) || now.Sub(last) > estateWarningGap {
		return time.Time{}, false
	}
	return last, true
}

func (s *Service) readEstateWarning() (estateWarning, bool) {
	var w estateWarning
	if s.estateDir == "" {
		return w, false
	}
	raw, err := os.ReadFile(filepath.Join(s.estateDir, estateWarningFile))
	if err != nil || json.Unmarshal(raw, &w) != nil {
		return estateWarning{}, false
	}
	return w, true
}

func (s *Service) recordEstateWarning(rec *EstatePolicyRecord, warnedAt time.Time, erasing bool) error {
	if s.estateDir == "" {
		return errorf(ErrorCodeUnavailable, "there is nowhere to record the warning, so nothing is erased")
	}
	raw, err := json.Marshal(estateWarning{
		OpenRequestedAt: rec.OpenRequestedAt, ShredDueAt: rec.ShredDueAt,
		LastWarnedAt: estateStamp(warnedAt), Erasing: erasing,
	})
	if err != nil {
		return wrapError(ErrorCodeInternal, "encode estate warning", err)
	}
	path := filepath.Join(s.estateDir, estateWarningFile)
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return wrapError(ErrorCodeInternal, "write estate warning", err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return wrapError(ErrorCodeInternal, "save estate warning", err)
	}
	return nil
}

func (s *Service) removeEstateWarning(ctx context.Context) {
	if s.estateDir == "" {
		return
	}
	if err := os.Remove(filepath.Join(s.estateDir, estateWarningFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.WarnContext(ctx, "remove estate warning failed", "component", "constitution", "err", err)
	}
}

func (s *Service) probeEstateNotifier(ctx context.Context, rec *EstatePolicyRecord, people []EstatePersonRecord) {
	now := s.now().UTC()
	if last, err := time.Parse(time.RFC3339, rec.NotifierCheckedAt); err == nil && now.Sub(last) < estateHealthInterval {
		return
	}
	status, detail := NotifierStatusManualOnly, ""
	if slices.ContainsFunc(people, func(p EstatePersonRecord) bool { return p.DeliveryKind == EstateDeliveryEmail }) {
		status = NotifierStatusOK
		switch {
		case s.trustees == nil || !s.trustees.Configured():
			status, detail = NotifierStatusError, "no mail account is set up"
		default:
			if err := s.trustees.Check(ctx); err != nil {
				status, detail = NotifierStatusError, "the mail account did not accept the sign-in"
				s.logger.WarnContext(ctx, "estate notifier check failed", "component", "constitution", "err", err)
			}
		}
	}
	if err := s.store.SetEstateNotifierHealth(ctx, rec.OwnerID, status, estateStamp(now), detail); err != nil {
		s.logger.WarnContext(ctx, "record estate notifier health failed", "component", "constitution", "err", err)
		return
	}
	if status == NotifierStatusError {
		s.alertOwner(ctx, rec.OwnerID, &EstateAlert{
			Key:    "estate-notifier-" + now.Format(time.DateOnly),
			Title:  "Your people could not be told",
			Body:   "The weekly check of the mail account for your people failed: " + detail + ".",
			Urgent: true,
		})
	}
	if status != rec.NotifierStatus {
		s.estateChanged(rec.OwnerID, "notifier_health")
	}
}

func (s *Service) validateEstateCheckin(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstatePolicyRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return EstatePolicyRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	rec, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		return EstatePolicyRecord{}, err
	}
	switch rec.DeadManState {
	case DeadManStateIdle:
	case DeadManStateChallengePending:
		if req == nil || strings.TrimSpace(req.ChallengeNonce) != rec.ChallengeNonce {
			return EstatePolicyRecord{}, errorf(ErrorCodeSignatureInvalid, "challenge_nonce does not match active estate dead-man challenge")
		}
	default:
		return EstatePolicyRecord{}, errorf(ErrorCodeConflict, "Aura already stopped: start it again with your fingerprint")
	}
	return rec, nil
}

func (s *Service) checkinResult(rec *EstatePolicyRecord, now time.Time) EstateCheckinResult {
	return EstateCheckinResult{
		OwnerID:          rec.OwnerID,
		DeadManState:     DeadManStateIdle,
		LastCheckinAt:    estateStamp(now),
		NextCheckinDueAt: estateStamp(now.Add(time.Duration(rec.DeadManWindowDays) * 24 * time.Hour)),
	}
}

func (s *Service) PreviewEstateCheckin(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstateCheckinResult, error) {
	rec, err := s.validateEstateCheckin(ctx, ownerID, req)
	if err != nil {
		return EstateCheckinResult{}, err
	}
	return s.checkinResult(&rec, s.now().UTC()), nil
}

func (s *Service) backToIdle(rec *EstatePolicyRecord, now time.Time) {
	rec.DeadManState = DeadManStateIdle
	rec.LastCheckinAt = estateStamp(now)
	rec.GraceStartedAt = ""
	rec.ChallengeNonce = ""
	rec.ChallengeAttempts = 0
	rec.NextChallengeAt = ""
	rec.UpdatedAt = estateStamp(now)
}

func (s *Service) EstateCheckin(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstateCheckinResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.validateEstateCheckin(ctx, ownerID, req)
	if err != nil {
		return EstateCheckinResult{}, err
	}
	now := s.now().UTC()
	from := rec.DeadManState
	s.backToIdle(&rec, now)
	moved, err := s.store.TransitionEstate(ctx, &rec, from)
	if err != nil {
		return EstateCheckinResult{}, err
	}
	if !moved {
		return EstateCheckinResult{}, errorf(ErrorCodeConflict, "the estate changed meanwhile, try again")
	}
	s.estateChanged(ownerID, "checkin")
	return s.checkinResult(&rec, now), nil
}

// SetEstateAway pauses the inactivity clock until the given time. A zero time
// ends the pause.
func (s *Service) SetEstateAway(ctx context.Context, ownerID string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		return err
	}
	if rec.DeadManState != DeadManStateIdle && rec.DeadManState != DeadManStateChallengePending {
		return errorf(ErrorCodeConflict, "Aura already stopped: start it again with your fingerprint")
	}
	now := s.now().UTC()
	if !until.IsZero() && (!until.After(now) || until.Sub(now) > MaxEstateAwayDays*24*time.Hour) {
		return errorf(ErrorCodeInvalidArgument, "away_until must be in the future and at most %d days ahead", MaxEstateAwayDays)
	}
	from := rec.DeadManState
	s.backToIdle(&rec, now)
	rec.AwayUntil = ""
	if !until.IsZero() {
		rec.AwayUntil = estateStamp(until)
	}
	moved, err := s.store.TransitionEstate(ctx, &rec, from)
	if err != nil {
		return err
	}
	if !moved {
		return errorf(ErrorCodeConflict, "the estate changed meanwhile, try again")
	}
	s.estateChanged(ownerID, "away")
	return nil
}

// RecordOwnerActivity counts the owner using Aura as a sign of life. It never
// answers a question that is already open.
func (s *Service) RecordOwnerActivity(ctx context.Context, ownerID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return nil
	}
	now := s.now().UTC()
	s.activityMu.Lock()
	if last, ok := s.activity[ownerID]; ok && now.Sub(last) < estateActivityDebounce {
		s.activityMu.Unlock()
		return nil
	}
	s.activity[ownerID] = now
	s.activityMu.Unlock()
	if err := s.store.TouchEstateCheckin(ctx, ownerID, estateStamp(now), estateStamp(now.Add(-estateActivityDebounce))); err != nil {
		s.forgetActivity(ownerID)
		return err
	}
	return nil
}

// TouchOwnerActivity records activity from a process that runs without the
// constitution module, such as the terminal chat.
func TouchOwnerActivity(ctx context.Context, db *sql.DB, ownerID string, now time.Time) error {
	store := &SQLiteStore{db: db}
	return store.TouchEstateCheckin(ctx, ownerID, estateStamp(now), estateStamp(now.Add(-estateActivityDebounce)))
}

func (s *Service) forgetActivity(ownerID string) {
	s.activityMu.Lock()
	delete(s.activity, ownerID)
	s.activityMu.Unlock()
}

// EstatePauseKeepsHomeRules reports that Aura is stopped only because the owner
// stayed away, and that the owner wants protective home rules to keep running.
func (s *Service) EstatePauseKeepsHomeRules(ctx context.Context, ownerID string) bool {
	halted, event, err := s.haltState(ctx, ownerID)
	if err != nil || !halted || event.Reason != HaltReasonEstateNobody {
		return false
	}
	rec, _, err := s.loadVerifiedEstate(ctx, ownerID)
	return err == nil && rec.KeepHomeSafetyRules
}

func estatePolicyHash(rec *EstatePolicyRecord, people []EstatePersonRecord, keyCheckTagB64 string) (string, error) {
	listed := make([]map[string]any, 0, len(people))
	for i := range people {
		p := &people[i]
		listed = append(listed, map[string]any{
			"id":                  p.ID,
			"display_name":        p.DisplayName,
			"delivery_kind":       p.DeliveryKind,
			"delivery_target":     p.DeliveryTarget,
			"share_index":         p.ShareIndex,
			"confirm_code_sha256": p.ConfirmCodeSHA256,
		})
	}
	keep := make([]string, 0, len(rec.Keep))
	for _, k := range rec.Keep {
		keep = append(keep, k.Kind+":"+k.ID)
	}
	raw, err := CanonicalJSON(map[string]any{
		"domain":                 "constitution.estate.policy.v2",
		"owner_id":               rec.OwnerID,
		"constitution_version":   rec.ConstitutionVersion,
		"threshold_k":            rec.ThresholdK,
		"total_n":                rec.TotalN,
		"dead_man_window_days":   rec.DeadManWindowDays,
		"preserve_circles":       rec.PreserveCircles,
		"shred_circles":          rec.ShredCircles,
		"keep":                   keep,
		"people":                 listed,
		"keep_home_safety_rules": rec.KeepHomeSafetyRules,
		"owner_notice_text":      rec.OwnerNoticeText,
		"post_mortem_simulation": rec.PostMortemSimulation,
		"key_check_tag_b64":      keyCheckTagB64,
	})
	if err != nil {
		return "", err
	}
	return sha256Hex(raw), nil
}

// ParseShareText accepts a share as printed on the page: the JSON envelope or
// its base64 form.
func ParseShareText(text string) (ShareEnvelope, error) {
	var env ShareEnvelope
	raw := []byte(strings.TrimSpace(text))
	if len(raw) > 0 && raw[0] != '{' {
		decoded, err := base64.StdEncoding.DecodeString(string(raw))
		if err != nil {
			return env, errorf(ErrorCodeInvalidArgument, "this is not a part")
		}
		raw = decoded
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, errorf(ErrorCodeInvalidArgument, "this is not a part")
	}
	return env, nil
}
