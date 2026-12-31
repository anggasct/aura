package constitution_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/constitution"
	"github.com/anggasct/aura/internal/platform/principal"
)

type fakeEstateData struct {
	areas        []constitution.EstateArea
	exports      [][]constitution.EstateKeep
	destroys     [][]constitution.EstateKeep
	destroyFails bool
	whileErasing func()
}

func (f *fakeEstateData) Areas(context.Context, string) ([]constitution.EstateArea, error) {
	return slices.Clone(f.areas), nil
}

func (f *fakeEstateData) Export(_ context.Context, _ string, keep []constitution.EstateKeep, w io.Writer) error {
	f.exports = append(f.exports, slices.Clone(keep))
	_, err := io.WriteString(w, "chosen data")
	return err
}

func (f *fakeEstateData) Destroy(_ context.Context, _ string, keep []constitution.EstateKeep) (int, error) {
	if f.destroyFails {
		return 0, errors.New("disk trouble")
	}
	if f.whileErasing != nil {
		f.whileErasing()
	}
	f.destroys = append(f.destroys, slices.Clone(keep))
	return 3, nil
}

type fakeTrusteeMail struct {
	sent     []constitution.TrusteeMessage
	checkErr error
	sendErr  error
	off      bool
}

func (f *fakeTrusteeMail) Configured() bool { return !f.off }

func (f *fakeTrusteeMail) Send(_ context.Context, m *constitution.TrusteeMessage) error {
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent = append(f.sent, *m)
	return nil
}

func (f *fakeTrusteeMail) Check(context.Context) error { return f.checkErr }

type fakeOwnerAlerts struct{ alerts []constitution.EstateAlert }

func (f *fakeOwnerAlerts) Alert(_ context.Context, _ string, a *constitution.EstateAlert) error {
	f.alerts = append(f.alerts, *a)
	return nil
}

func (f *fakeOwnerAlerts) titled(title string) int {
	n := 0
	for i := range f.alerts {
		if f.alerts[i].Title == title {
			n++
		}
	}
	return n
}

type estateHarness struct {
	t      *testing.T
	clock  *fakeClock
	data   *fakeEstateData
	mail   *fakeTrusteeMail
	alerts *fakeOwnerAlerts
	root   string
	deps   *constitution.ModuleDeps
	svc    *constitution.Service
}

func newEstateHarness(t *testing.T) *estateHarness {
	t.Helper()
	h := &estateHarness{
		t:     t,
		clock: &fakeClock{now: time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)},
		data: &fakeEstateData{areas: []constitution.EstateArea{
			{Kind: constitution.ResourceKindProject, ID: "house", Label: "House", Items: 4, Keepable: true},
			{Kind: constitution.ResourceKindSession, ID: constitution.EstateKeepAll, Label: "Chats", Items: 9, Keepable: true},
		}},
		mail:   &fakeTrusteeMail{},
		alerts: &fakeOwnerAlerts{},
		root:   t.TempDir(),
	}
	h.deps = &constitution.ModuleDeps{
		Config:      constitution.Config{Enabled: true, DeadManGraceHours: 72},
		DataRoot:    h.root,
		DB:          openConstitutionDB(t),
		EstateData:  h.data,
		Trustees:    h.mail,
		OwnerAlerts: h.alerts,
		Now:         h.clock.Now,
	}
	h.restart()
	return h
}

func (h *estateHarness) restart() {
	h.t.Helper()
	mod, err := constitution.New(h.deps)
	if err != nil {
		h.t.Fatalf("constitution.New: %v", err)
	}
	h.svc = mod.Service()
}

func setupRequest() *constitution.EstateSetupRequest {
	return &constitution.EstateSetupRequest{
		People: []constitution.EstatePersonInput{
			{Name: "Rina", DeliveryKind: constitution.EstateDeliveryEmail, Email: "rina@example.test"},
			{Name: "Budi", DeliveryKind: constitution.EstateDeliveryEmail, Email: "budi@example.test"},
			{Name: "Notary Senja", DeliveryKind: constitution.EstateDeliveryManual},
		},
		ThresholdK:          2,
		DeadManWindowDays:   60,
		Keep:                []constitution.EstateKeep{{Kind: constitution.ResourceKindProject, ID: "house"}},
		NoticeText:          "Please look after the house papers.",
		DestroyConfirmation: constitution.EstateDestroyPhrase,
	}
}

func (h *estateHarness) setup() []constitution.EstateShareIssued {
	h.t.Helper()
	res, err := h.svc.SetupEstate(h.t.Context(), principal.OwnerID, setupRequest())
	if err != nil {
		h.t.Fatalf("SetupEstate: %v", err)
	}
	return res.Shares
}

func (h *estateHarness) evaluate() constitution.DeadManEvaluation {
	h.t.Helper()
	res, err := h.svc.EvaluateDeadManSwitch(h.t.Context(), principal.OwnerID)
	if err != nil {
		h.t.Fatalf("EvaluateDeadManSwitch: %v", err)
	}
	return res
}

func (h *estateHarness) state() constitution.EstateStatus {
	h.t.Helper()
	status, err := h.svc.EstateState(h.t.Context(), principal.OwnerID)
	if err != nil {
		h.t.Fatalf("EstateState: %v", err)
	}
	return status
}

// pass runs the clock the way a server that stays on would.
func (h *estateHarness) pass(days int) {
	h.t.Helper()
	for range days {
		h.clock.Advance(24 * time.Hour)
		h.evaluate()
	}
}

// stopByAbsence lets the whole countdown pass without the owner.
func (h *estateHarness) stopByAbsence() {
	h.t.Helper()
	h.clock.Advance(60 * 24 * time.Hour)
	h.evaluate()
	for range 3 {
		h.clock.Advance(24 * time.Hour)
		h.evaluate()
	}
	if got := h.state().State; got != constitution.DeadManStateHaltedAwaitingQuorum {
		h.t.Fatalf("state = %q, want halted", got)
	}
}

func (h *estateHarness) open(shares []constitution.EstateShareIssued, deliverErr error) (string, error) {
	h.t.Helper()
	var got bytes.Buffer
	err := h.svc.OpenEstate(h.t.Context(), principal.OwnerID,
		[]constitution.ShareEnvelope{shares[0].Share, shares[2].Share},
		func(r io.Reader, _ int64) error {
			if deliverErr != nil {
				return deliverErr
			}
			_, err := io.Copy(&got, r)
			return err
		})
	return got.String(), err
}

func TestEstateSetupStoresNoShareAndChecksParts(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()

	unconfirmed := setupRequest()
	unconfirmed.DestroyConfirmation = ""
	if _, err := h.svc.SetupEstate(ctx, principal.OwnerID, unconfirmed); !constitution.IsCode(err, constitution.ErrorCodeInvalidArgument) {
		t.Fatalf("setup without the typed word = %v, want invalid_argument", err)
	}
	unknown := setupRequest()
	unknown.Keep = []constitution.EstateKeep{{Kind: constitution.ResourceKindProject, ID: "nowhere"}}
	if _, err := h.svc.SetupEstate(ctx, principal.OwnerID, unknown); !constitution.IsCode(err, constitution.ErrorCodeInvalidArgument) {
		t.Fatalf("setup keeping an unknown area = %v, want invalid_argument", err)
	}

	shares := h.setup()
	if len(shares) != 3 {
		t.Fatalf("shares = %d, want 3", len(shares))
	}

	secrets := make([]string, 0, 6)
	for _, s := range shares {
		secrets = append(secrets, s.ConfirmCode, s.Share.ShareB64)
	}
	rows, err := h.deps.DB.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		for _, value := range tableText(t, h, table) {
			for _, secret := range secrets {
				if strings.Contains(value, secret) {
					t.Fatalf("table %s holds a share or a code", table)
				}
			}
		}
	}

	good := []constitution.ShareEnvelope{shares[1].Share, shares[2].Share}
	if err := h.svc.VerifyEstateShares(ctx, principal.OwnerID, good); err != nil {
		t.Fatalf("VerifyEstateShares with 2 parts: %v", err)
	}
	for name, parts := range map[string][]constitution.ShareEnvelope{
		"one part":  good[:1],
		"same part": {shares[1].Share, shares[1].Share},
	} {
		if err := h.svc.VerifyEstateShares(ctx, principal.OwnerID, parts); !constitution.IsCode(err, constitution.ErrorCodeEstateQuorumError) {
			t.Fatalf("%s = %v, want estate_quorum_failed", name, err)
		}
	}

	if err := h.svc.ConfirmEstatePerson(ctx, principal.OwnerID, shares[0].PersonID, "WRONG1"); !constitution.IsCode(err, constitution.ErrorCodeInvalidArgument) {
		t.Fatalf("wrong code = %v, want invalid_argument", err)
	}
	if err := h.svc.ConfirmEstatePerson(ctx, principal.OwnerID, shares[0].PersonID, strings.ToLower(shares[0].ConfirmCode)); err != nil {
		t.Fatalf("ConfirmEstatePerson: %v", err)
	}
	overview, err := h.svc.EstateOverview(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("EstateOverview: %v", err)
	}
	if !overview.Configured || overview.People[0].ConfirmedAt == "" || overview.People[1].ConfirmedAt != "" {
		t.Fatalf("overview people = %+v", overview.People)
	}
	if !overview.Areas[0].Kept || overview.Areas[1].Kept {
		t.Fatalf("overview areas = %+v", overview.Areas)
	}
	raw, err := json.Marshal(overview)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(raw), secret) {
			t.Fatal("overview holds a share or a code")
		}
	}
}

func tableText(t *testing.T, h *estateHarness, table string) []string {
	t.Helper()
	rows, err := h.deps.DB.QueryContext(t.Context(), `SELECT * FROM `+table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(any)
		}
		if err := rows.Scan(values...); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(raw))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEstateCountdownSendsEveryQuestionAcrossRestarts(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()
	h.setup()

	h.clock.Advance(30 * 24 * time.Hour)
	if err := h.svc.RecordOwnerActivity(ctx, principal.OwnerID); err != nil {
		t.Fatalf("RecordOwnerActivity: %v", err)
	}
	h.clock.Advance(59 * 24 * time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateIdle {
		t.Fatalf("activity did not restart the clock: %q", got)
	}

	if err := h.svc.SetEstateAway(ctx, principal.OwnerID, h.clock.Now().Add(181*24*time.Hour)); !constitution.IsCode(err, constitution.ErrorCodeInvalidArgument) {
		t.Fatalf("away 181 days = %v, want invalid_argument", err)
	}
	if err := h.svc.SetEstateAway(ctx, principal.OwnerID, h.clock.Now().Add(100*24*time.Hour)); err != nil {
		t.Fatalf("SetEstateAway: %v", err)
	}
	h.clock.Advance(159 * 24 * time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateIdle {
		t.Fatalf("away did not pause the clock: %q", got)
	}

	h.clock.Advance(24 * time.Hour)
	first := h.evaluate()
	if first.State != constitution.DeadManStateChallengePending || h.alerts.titled("Are you there?") != 1 {
		t.Fatalf("first question = %+v, alerts %d", first, h.alerts.titled("Are you there?"))
	}
	if err := h.svc.RecordOwnerActivity(ctx, principal.OwnerID); err != nil {
		t.Fatal(err)
	}
	if got := h.state().State; got != constitution.DeadManStateChallengePending {
		t.Fatalf("activity answered the question: %q", got)
	}

	// The server is off for two weeks: the other two questions still go out first.
	h.clock.Advance(14 * 24 * time.Hour)
	h.restart()
	if got := h.evaluate().State; got != constitution.DeadManStateChallengePending || h.alerts.titled("Are you there?") != 2 {
		t.Fatalf("after downtime state %q, questions %d", got, h.alerts.titled("Are you there?"))
	}
	h.evaluate()
	if h.alerts.titled("Are you there?") != 2 {
		t.Fatal("a second question went out without a day between")
	}
	h.clock.Advance(24 * time.Hour)
	h.restart()
	h.evaluate()
	h.clock.Advance(23 * time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateChallengePending {
		t.Fatalf("stopped before the last question had a day: %q", got)
	}
	if len(h.mail.sent) != 0 {
		t.Fatal("people were told before Aura stopped")
	}
	h.clock.Advance(time.Hour)
	stopped := h.evaluate()
	if stopped.State != constitution.DeadManStateHaltedAwaitingQuorum || !stopped.Halted {
		t.Fatalf("stopped = %+v", stopped)
	}
	halted, err := h.svc.IsHalted(ctx, principal.OwnerID)
	if err != nil || !halted {
		t.Fatalf("IsHalted = %v, %v", halted, err)
	}

	if len(h.mail.sent) != 2 {
		t.Fatalf("mails = %d, want one per person with an address", len(h.mail.sent))
	}
	for _, m := range h.mail.sent {
		if !strings.HasPrefix(m.Body, "Please look after the house papers.") {
			t.Fatalf("body without the owner note: %q", m.Body)
		}
		for _, leak := range []string{"http", "/estate", "Rina", "Budi", "Senja", "2", "3"} {
			if strings.Contains(m.Body+m.Subject, leak) {
				t.Fatalf("notice leaks %q: %q", leak, m.Body)
			}
		}
	}
	h.clock.Advance(6 * 24 * time.Hour)
	h.evaluate()
	if len(h.mail.sent) != 2 {
		t.Fatal("people were written to again within a week")
	}
	h.clock.Advance(24 * time.Hour)
	h.evaluate()
	if len(h.mail.sent) != 4 {
		t.Fatalf("mails after a week = %d, want 4", len(h.mail.sent))
	}
}

func TestEstateCheckinNeedsTheQuestionNonce(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()
	h.setup()
	h.clock.Advance(60 * 24 * time.Hour)
	question := h.evaluate()

	if _, err := h.svc.EstateCheckin(ctx, principal.OwnerID, &constitution.EstateCheckinRequest{}); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("check-in without nonce = %v", err)
	}
	res, err := h.svc.EstateCheckin(ctx, principal.OwnerID, &constitution.EstateCheckinRequest{ChallengeNonce: question.ChallengeNonce})
	if err != nil || res.DeadManState != constitution.DeadManStateIdle {
		t.Fatalf("EstateCheckin = %+v, %v", res, err)
	}
	h.clock.Advance(59 * 24 * time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateIdle {
		t.Fatalf("state after check-in = %q", got)
	}
}

func TestEstateOpenWaitsSevenDaysAndCanBeCancelled(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()
	shares := h.setup()

	if _, err := h.open(shares, nil); !constitution.IsCode(err, constitution.ErrorCodeEstateNotOpenable) {
		t.Fatalf("open while the owner is around = %v, want estate_not_openable", err)
	}
	h.stopByAbsence()

	if err := h.svc.OpenEstate(ctx, principal.OwnerID, []constitution.ShareEnvelope{shares[0].Share},
		func(io.Reader, int64) error { return nil }); !constitution.IsCode(err, constitution.ErrorCodeEstateQuorumError) {
		t.Fatalf("open with one part = %v", err)
	}
	lost := errors.New("connection lost")
	if _, err := h.open(shares, lost); !errors.Is(err, lost) {
		t.Fatalf("failed delivery = %v", err)
	}
	if got := h.state().State; got != constitution.DeadManStateHaltedAwaitingQuorum {
		t.Fatalf("a failed delivery started the countdown: %q", got)
	}

	body, err := h.open(shares, nil)
	if err != nil || body != "chosen data" {
		t.Fatalf("open = %q, %v", body, err)
	}
	status := h.state()
	if status.State != constitution.DeadManStateOpenPendingShred || status.ShredDueAt != h.clock.Now().Add(7*24*time.Hour).Format(time.RFC3339) {
		t.Fatalf("status = %+v", status)
	}
	if _, err := h.open(shares, nil); !constitution.IsCode(err, constitution.ErrorCodeEstateNotOpenable) {
		t.Fatalf("second open = %v", err)
	}
	h.pass(5)
	h.restart()
	h.pass(1)
	if len(h.data.destroys) != 0 {
		t.Fatal("destroyed before seven days")
	}
	if h.state().ShredDueAt != status.ShredDueAt {
		t.Fatal("restart moved the countdown")
	}

	if _, resumed, err := h.svc.ResumeWithVerifiedOwnerProof(ctx, principal.OwnerID); err != nil || !resumed {
		t.Fatalf("resume = %v, %v", resumed, err)
	}
	if got := h.state(); got.State != constitution.DeadManStateIdle || got.ShredDueAt != "" {
		t.Fatalf("after resume = %+v", got)
	}
	h.clock.Advance(30 * 24 * time.Hour)
	h.evaluate()
	if len(h.data.destroys) != 0 {
		t.Fatal("destroyed after the owner came back")
	}
}

func TestEstateDestroysOnlyAfterTheWaitAndKeepsTheChosenList(t *testing.T) {
	h := newEstateHarness(t)
	shares := h.setup()
	h.stopByAbsence()
	if _, err := h.open(shares, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	h.pass(6)
	h.clock.Advance(24 * time.Hour)
	h.data.destroyFails = true
	if _, err := h.svc.EvaluateDeadManSwitch(t.Context(), principal.OwnerID); err == nil {
		t.Fatal("a failed destruction was reported as done")
	}
	if got := h.state().State; got != constitution.DeadManStateOpenPendingShred {
		t.Fatalf("state after failure = %q", got)
	}
	h.data.destroyFails = false
	h.pass(3)
	if len(h.data.destroys) != 0 {
		t.Fatal("tried again without new notice")
	}
	h.pass(1)
	if got := h.evaluate(); got.State != constitution.DeadManStateActivated || !got.Halted {
		t.Fatalf("evaluation = %+v", got)
	}
	want := []constitution.EstateKeep{{Kind: constitution.ResourceKindProject, ID: "house"}}
	if len(h.data.destroys) != 1 || !slices.Equal(h.data.destroys[0], want) {
		t.Fatalf("destroys = %v", h.data.destroys)
	}
}

func TestEstateRefusesAChangedPolicy(t *testing.T) {
	for name, change := range map[string]string{
		"kept list":     `UPDATE estate_policy SET keep_json = '[]'`,
		"mail address":  `UPDATE estate_person SET delivery_target = 'other@example.test' WHERE share_index = 1`,
		"window":        `UPDATE estate_policy SET dead_man_window_days = 14`,
		"person gone":   `DELETE FROM estate_person WHERE share_index = 2`,
		"home rules":    `UPDATE estate_policy SET keep_home_safety_rules = 0`,
		"owner message": `UPDATE estate_policy SET owner_notice_text = 'send money'`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newEstateHarness(t)
			h.setup()
			if _, err := h.deps.DB.ExecContext(t.Context(), change); err != nil {
				t.Fatal(err)
			}
			if _, err := h.svc.LoadVerifiedEstatePolicy(t.Context(), principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
				t.Fatalf("after %s = %v, want signature_invalid", name, err)
			}
		})
	}
}

func TestEstateRefusesAShortenedWait(t *testing.T) {
	h := newEstateHarness(t)
	shares := h.setup()
	h.stopByAbsence()
	if _, err := h.open(shares, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := h.deps.DB.ExecContext(t.Context(), `UPDATE estate_policy SET shred_due_at = open_requested_at`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.EvaluateDeadManSwitch(t.Context(), principal.OwnerID); !constitution.IsCode(err, constitution.ErrorCodeSignatureInvalid) {
		t.Fatalf("shortened wait = %v, want signature_invalid", err)
	}
	if len(h.data.destroys) != 0 {
		t.Fatal("destroyed early")
	}
}

func TestEstatePauseKeepsHomeRulesOnlyForAbsence(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()
	h.setup()
	if h.svc.EstatePauseKeepsHomeRules(ctx, principal.OwnerID) {
		t.Fatal("not stopped yet")
	}
	h.stopByAbsence()
	if !h.svc.EstatePauseKeepsHomeRules(ctx, principal.OwnerID) {
		t.Fatal("protective home rules should keep running")
	}
	if _, err := h.svc.Halt(ctx, principal.OwnerID, &constitution.HaltRequest{Reason: "owner_halt"}); err != nil {
		t.Fatal(err)
	}
	if h.svc.EstatePauseKeepsHomeRules(ctx, principal.OwnerID) {
		t.Fatal("a stop by the owner must stop home rules too")
	}
}

func TestEstateMailCheckIsWeeklyAndTold(t *testing.T) {
	h := newEstateHarness(t)
	ctx := t.Context()
	h.setup()
	h.evaluate()
	overview, err := h.svc.EstateOverview(ctx, principal.OwnerID)
	if err != nil || overview.NotifierStatus != constitution.NotifierStatusOK {
		t.Fatalf("status = %q, %v", overview.NotifierStatus, err)
	}
	h.mail.checkErr = errors.New("535 bad credentials")
	h.clock.Advance(6 * 24 * time.Hour)
	h.evaluate()
	if h.alerts.titled("Your people could not be told") != 0 {
		t.Fatal("checked more than weekly")
	}
	h.clock.Advance(24 * time.Hour)
	h.evaluate()
	overview, err = h.svc.EstateOverview(ctx, principal.OwnerID)
	if err != nil || overview.NotifierStatus != constitution.NotifierStatusError || h.alerts.titled("Your people could not be told") != 1 {
		t.Fatalf("status = %q, alerts %d, %v", overview.NotifierStatus, h.alerts.titled("Your people could not be told"), err)
	}
}

func TestEstateOfflineOpenChangesNothing(t *testing.T) {
	h := newEstateHarness(t)
	shares := h.setup()
	var out bytes.Buffer
	if err := h.svc.OpenEstateOffline(t.Context(), principal.OwnerID,
		[]constitution.ShareEnvelope{shares[0].Share, shares[1].Share}, &out); err != nil {
		t.Fatalf("OpenEstateOffline: %v", err)
	}
	if out.String() != "chosen data" || h.state().State != constitution.DeadManStateIdle || len(h.data.destroys) != 0 {
		t.Fatalf("offline open changed something: %q %q", out.String(), h.state().State)
	}
}

func openedEstate(t *testing.T) *estateHarness {
	t.Helper()
	h := newEstateHarness(t)
	shares := h.setup()
	h.stopByAbsence()
	if _, err := h.open(shares, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	return h
}

func TestEstateWarnsAgainAfterTheServerWasOff(t *testing.T) {
	h := openedEstate(t)
	h.clock.Advance(30 * 24 * time.Hour)
	before := len(h.alerts.alerts)
	h.evaluate()
	if len(h.data.destroys) != 0 {
		t.Fatal("erased on the first run after a long break")
	}
	if len(h.alerts.alerts) == before {
		t.Fatal("no new warning after the break")
	}
	if want := h.clock.Now().Add(72 * time.Hour).Format(time.RFC3339); h.state().ShredDueAt != want {
		t.Fatalf("shred due = %s, want %s", h.state().ShredDueAt, want)
	}
	h.pass(2)
	if len(h.data.destroys) != 0 {
		t.Fatal("erased before the new notice ran out")
	}
	h.pass(1)
	if len(h.data.destroys) != 1 {
		t.Fatalf("destroys = %d, want 1", len(h.data.destroys))
	}
}

func TestEstateRestoredDataGetsNoticeBeforeItIsErasedAgain(t *testing.T) {
	for _, state := range []string{constitution.DeadManStateOpenPendingShred, constitution.DeadManStateErasing} {
		t.Run(state, func(t *testing.T) {
			h := openedEstate(t)
			h.pass(7)
			if len(h.data.destroys) != 1 {
				t.Fatalf("destroys = %d, want 1", len(h.data.destroys))
			}
			// A backup taken during the wait brings the old state back.
			if _, err := h.deps.DB.ExecContext(t.Context(), `UPDATE estate_policy SET dead_man_state = ?`, state); err != nil {
				t.Fatal(err)
			}
			h.evaluate()
			if len(h.data.destroys) != 1 {
				t.Fatal("restored data was erased at once")
			}
			if got := h.state().State; got != constitution.DeadManStateOpenPendingShred {
				t.Fatalf("state = %q", got)
			}
		})
	}
}

func TestEstateCannotBeResumedWhileErasing(t *testing.T) {
	h := openedEstate(t)
	var resumeErr error
	h.data.whileErasing = func() {
		_, _, resumeErr = h.svc.ResumeWithVerifiedOwnerProof(t.Context(), principal.OwnerID)
	}
	h.pass(7)
	if !constitution.IsCode(resumeErr, constitution.ErrorCodeConflict) {
		t.Fatalf("resume while erasing = %v, want conflict", resumeErr)
	}
	if got := h.state().State; got != constitution.DeadManStateActivated {
		t.Fatalf("state = %q", got)
	}
}

func TestEstateActivityFromAnotherProcessResetsTheClock(t *testing.T) {
	h := newEstateHarness(t)
	h.setup()
	h.clock.Advance(59 * 24 * time.Hour)
	if err := constitution.TouchOwnerActivity(t.Context(), h.deps.DB, principal.OwnerID, h.clock.Now()); err != nil {
		t.Fatalf("TouchOwnerActivity: %v", err)
	}
	h.clock.Advance(2 * 24 * time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateIdle {
		t.Fatalf("state = %q, want idle", got)
	}
}

func (h *estateHarness) warningRecord() string {
	return filepath.Join(h.root, "estate-warnings.json")
}

func TestEstateWarnsOnceADayDuringTheWait(t *testing.T) {
	h := openedEstate(t)
	before := h.alerts.titled("Your people opened your data")
	for range 3 * 24 * 12 {
		h.clock.Advance(5 * time.Minute)
		h.evaluate()
	}
	if got := h.alerts.titled("Your people opened your data") - before; got != 3 {
		t.Fatalf("alerts over three days = %d, want 3", got)
	}
}

func TestEstateForgetsTheWarningWhenTheOwnerReturns(t *testing.T) {
	h := openedEstate(t)
	if _, err := os.Stat(h.warningRecord()); err != nil {
		t.Fatalf("warning record: %v", err)
	}
	if _, _, err := h.svc.ResumeWithVerifiedOwnerProof(t.Context(), principal.OwnerID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := os.Stat(h.warningRecord()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a restored backup would count as already warned: %v", err)
	}
}

func TestEstateLetsTheOwnerBackAfterACrashWhileErasing(t *testing.T) {
	h := openedEstate(t)
	h.crashWhileErasing()
	if _, resumed, err := h.svc.ResumeWithVerifiedOwnerProof(t.Context(), principal.OwnerID); err != nil || !resumed {
		t.Fatalf("resume = %v, %v", resumed, err)
	}
	if got := h.state().State; got != constitution.DeadManStateIdle {
		t.Fatalf("state = %q", got)
	}
}

func TestEstateWarnsBeforeFinishingAnOldErasure(t *testing.T) {
	h := openedEstate(t)
	h.crashWhileErasing()
	h.clock.Advance(30 * 24 * time.Hour)
	before := h.alerts.titled("Your people opened your data")
	h.evaluate()
	if len(h.data.destroys) != 0 || h.alerts.titled("Your people opened your data") != before+1 {
		t.Fatalf("destroys = %d, alerts = %d", len(h.data.destroys), h.alerts.titled("Your people opened your data")-before)
	}
}

func TestEstateNeitherErasesNorFloodsWithoutAWarningRecord(t *testing.T) {
	h := openedEstate(t)
	if err := os.Remove(h.warningRecord()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h.warningRecord(), 0o700); err != nil {
		t.Fatal(err)
	}
	before := len(h.alerts.alerts)
	for range 20 {
		h.clock.Advance(24 * time.Hour)
		if _, err := h.svc.EvaluateDeadManSwitch(t.Context(), principal.OwnerID); err == nil {
			t.Fatal("a warning that could not be recorded was not reported")
		}
	}
	if len(h.data.destroys) != 0 || len(h.alerts.alerts) != before {
		t.Fatalf("destroys = %d, new alerts = %d", len(h.data.destroys), len(h.alerts.alerts)-before)
	}
}

// crashWhileErasing leaves the claim behind with nobody working on it.
func (h *estateHarness) crashWhileErasing() {
	h.t.Helper()
	if _, err := h.deps.DB.ExecContext(h.t.Context(), `UPDATE estate_policy SET dead_man_state = 'erasing'`); err != nil {
		h.t.Fatal(err)
	}
}

func TestEstateFinishesAFreshInterruptedErasure(t *testing.T) {
	h := openedEstate(t)
	h.pass(6)
	h.clock.Advance(24 * time.Hour)
	// The process stops between claiming the data and finishing.
	h.data.whileErasing = func() { panic("stopped") }
	func() {
		defer func() { _ = recover() }()
		_, _ = h.svc.EvaluateDeadManSwitch(t.Context(), principal.OwnerID)
	}()
	h.data.whileErasing = nil
	h.restart()
	h.clock.Advance(time.Hour)
	if got := h.evaluate().State; got != constitution.DeadManStateActivated || len(h.data.destroys) != 1 {
		t.Fatalf("state = %q, destroys = %d", got, len(h.data.destroys))
	}
}

func TestEstateWarnsAfterARestoreThatUndoesAnErasureOrAnExtension(t *testing.T) {
	for name, change := range map[string]struct {
		before func(*estateHarness)
		query  string
	}{
		"erasing began": {
			before: func(h *estateHarness) {
				h.pass(6)
				h.clock.Advance(24 * time.Hour)
				h.data.whileErasing = func() { panic("stopped") }
				defer func() { _ = recover(); h.data.whileErasing = nil; h.restart() }()
				_, _ = h.svc.EvaluateDeadManSwitch(h.t.Context(), principal.OwnerID)
			},
			query: `UPDATE estate_policy SET dead_man_state = 'open_pending_shred'`,
		},
		"wait was extended": {
			before: func(h *estateHarness) {
				h.clock.Advance(20 * 24 * time.Hour)
				h.evaluate()
				h.clock.Advance(24 * time.Hour)
			},
			query: `UPDATE estate_policy SET shred_due_at = strftime('%Y-%m-%dT%H:%M:%SZ', open_requested_at, '+7 days')`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := openedEstate(t)
			change.before(h)
			if _, err := h.deps.DB.ExecContext(t.Context(), change.query); err != nil {
				t.Fatal(err)
			}
			before := h.alerts.titled("Your people opened your data")
			h.evaluate()
			if len(h.data.destroys) != 0 || h.alerts.titled("Your people opened your data") != before+1 {
				t.Fatalf("destroys = %d, new alerts = %d", len(h.data.destroys), h.alerts.titled("Your people opened your data")-before)
			}
		})
	}
}
