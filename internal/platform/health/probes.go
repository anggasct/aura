package health

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

type ProbeBody struct {
	Status    string    `json:"status"`
	Code      string    `json:"code"`
	Version   string    `json:"version,omitempty"`
	Commit    string    `json:"commit,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

type ProbeFinding struct {
	Component   string    `json:"component"`
	Code        string    `json:"code"`
	Status      Status    `json:"status"`
	Severity    Severity  `json:"severity"`
	Remediation string    `json:"remediation,omitempty"`
	Stale       bool      `json:"stale,omitempty"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
	CheckedAt   time.Time `json:"checked_at"`
}

type FindingsBody struct {
	Status    string         `json:"status"`
	Code      string         `json:"code"`
	Version   string         `json:"version,omitempty"`
	Commit    string         `json:"commit,omitempty"`
	CheckedAt time.Time      `json:"checked_at"`
	Findings  []ProbeFinding `json:"findings"`
}

const (
	ProbeStatusAlive    = "alive"
	ProbeStatusReady    = "ready"
	ProbeStatusNotReady = "not_ready"

	ProbeCodeStarting      = "starting"
	ProbeCodeDraining      = "draining"
	ProbeCodeReady         = "ready"
	ProbeCodeReadyDegraded = "degraded"
	ProbeCodeIrrecoverable = "irrecoverable"
)

type Liveness struct {
	alive atomic.Bool
}

func NewLiveness() *Liveness {
	l := &Liveness{}
	l.alive.Store(true)
	return l
}

func (l *Liveness) Alive() bool { return l.alive.Load() }

func (l *Liveness) SetIrrecoverable() { l.alive.Store(false) }

type Readiness struct {
	started  atomic.Bool
	draining atomic.Bool
}

func NewReadiness() *Readiness { return &Readiness{} }

func (r *Readiness) SetStarted()               { r.started.Store(true) }
func (r *Readiness) SetDraining(draining bool) { r.draining.Store(draining) }
func (r *Readiness) Draining() bool            { return r.draining.Load() }

func intakeBlocking(f *Finding) bool {
	switch {
	case f.Component == ComponentMigration || f.Component == ComponentSandbox:
		return f.Status != StatusUp
	case f.Component == ComponentStorage || strings.HasPrefix(f.Component, ComponentStorage+"/"):
		return f.Status == StatusDown || f.Status == StatusUnknown
	case f.Component == ComponentCapability || strings.HasPrefix(f.Component, ComponentCapability+"/"):
		return f.Status == StatusDown
	case f.Component == ComponentDurableHost:
		return f.Status != StatusUp
	default:
		return false
	}
}

func (r *Readiness) Probe(findings []Finding) (ready bool, code string) {
	if !r.started.Load() {
		return false, ProbeCodeStarting
	}
	if r.draining.Load() {
		return false, ProbeCodeDraining
	}
	blocking := FindBlocking(findings)
	if len(blocking) > 0 {
		return false, blocking[0].Component + "." + blocking[0].Code
	}
	if WorstStatus(findings) != StatusUp {
		return true, ProbeCodeReadyDegraded
	}
	return true, ProbeCodeReady
}

func FindBlocking(findings []Finding) []Finding {
	var blocking []Finding
	for i := range findings {
		if intakeBlocking(&findings[i]) {
			blocking = append(blocking, findings[i])
		}
	}
	return blocking
}

func LivenessHandler(live *Liveness, version string, now func() time.Time) http.HandlerFunc {
	return LivenessHandlerWithCommit(live, version, "", now)
}

func LivenessHandlerWithCommit(live *Liveness, version, commit string, now func() time.Time) http.HandlerFunc {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body := ProbeBody{Version: version, Commit: commit, CheckedAt: now()}
		status := http.StatusOK
		if live.Alive() {
			body.Status = ProbeStatusAlive
			body.Code = ProbeStatusAlive
		} else {
			body.Status = ProbeStatusNotReady
			body.Code = ProbeCodeIrrecoverable
			status = http.StatusServiceUnavailable
		}
		writeProbe(w, r, status, &body)
	}
}

func ReadinessHandler(ready *Readiness, evaluate func(ctx context.Context) []Finding, version string, now func() time.Time) http.HandlerFunc {
	return ReadinessHandlerWithCommit(ready, evaluate, version, "", now)
}

func ReadinessHandlerWithCommit(ready *Readiness, evaluate func(ctx context.Context) []Finding, version, commit string, now func() time.Time) http.HandlerFunc {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		findings := evaluate(r.Context())
		ok, code := ready.Probe(findings)
		body := ProbeBody{Code: code, Version: version, Commit: commit, CheckedAt: now()}
		status := http.StatusOK
		if ok {
			body.Status = ProbeStatusReady
		} else {
			body.Status = ProbeStatusNotReady
			status = http.StatusServiceUnavailable
		}
		writeProbe(w, r, status, &body)
	}
}

func FindingsHandler(ready *Readiness, evaluate func(ctx context.Context) []Finding, version string, now func() time.Time) http.HandlerFunc {
	return FindingsHandlerWithCommit(ready, evaluate, version, "", now)
}

func FindingsHandlerWithCommit(ready *Readiness, evaluate func(ctx context.Context) []Finding, version, commit string, now func() time.Time) http.HandlerFunc {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		findings := evaluate(r.Context())
		ok, code := ready.Probe(findings)
		body := FindingsBody{
			Status:    ProbeStatusNotReady,
			Code:      code,
			Version:   version,
			Commit:    commit,
			CheckedAt: now(),
			Findings:  projectFindings(findings),
		}
		if ok {
			body.Status = ProbeStatusReady
		}
		writeProbeJSON(w, r, http.StatusOK, body)
	}
}

func projectFindings(findings []Finding) []ProbeFinding {
	type dedupeKey struct {
		component   string
		code        string
		status      Status
		severity    Severity
		remediation string
		stale       bool
	}
	byKey := make(map[dedupeKey]*ProbeFinding, len(findings))
	for i := range findings {
		f := &findings[i]
		sev := cmp.Or(f.Severity, SeverityFor(f.Status))
		rem := f.Remediation
		if f.Status == StatusUp {
			rem = ""
		}
		key := dedupeKey{
			component:   f.Component,
			code:        f.Code,
			status:      f.Status,
			severity:    sev,
			remediation: rem,
			stale:       f.Stale,
		}
		existing, exists := byKey[key]
		if !exists {
			byKey[key] = &ProbeFinding{
				Component:   f.Component,
				Code:        f.Code,
				Status:      f.Status,
				Severity:    sev,
				Remediation: rem,
				Stale:       f.Stale,
				FirstSeen:   f.FirstSeen,
				LastSeen:    f.LastSeen,
				CheckedAt:   f.CheckedAt,
			}
			continue
		}
		if !f.FirstSeen.IsZero() && (existing.FirstSeen.IsZero() || f.FirstSeen.Before(existing.FirstSeen)) {
			existing.FirstSeen = f.FirstSeen
		}
		if f.LastSeen.After(existing.LastSeen) {
			existing.LastSeen = f.LastSeen
		}
		if f.CheckedAt.After(existing.CheckedAt) {
			existing.CheckedAt = f.CheckedAt
		}
	}
	projected := make([]ProbeFinding, 0, len(byKey))
	for _, pf := range byKey {
		projected = append(projected, *pf)
	}
	slices.SortFunc(projected, func(a, b ProbeFinding) int {
		if c := cmp.Compare(a.Component, b.Component); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Status, b.Status); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Severity, b.Severity); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Remediation, b.Remediation); c != 0 {
			return c
		}
		switch {
		case a.Stale == b.Stale:
			return 0
		case !a.Stale && b.Stale:
			return -1
		default:
			return 1
		}
	})
	return projected
}

func writeProbe(w http.ResponseWriter, r *http.Request, status int, body *ProbeBody) {
	writeProbeJSON(w, r, status, body)
}

func writeProbeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	encoded, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "probe encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(encoded)
}

const ComponentStorage = "storage"
