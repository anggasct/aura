// Package delegation measures how well a model decides who does a piece of work:
// Aura itself, General, or one of the owner's personas.
package delegation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	RunsPerCase    = 3
	AccessRead     = "read"
	AccessWrite    = "write"
	GeneralPersona = "general"
)

// Set is the case file: the personas an installation may have and the requests.
type Set struct {
	Personas []Persona `yaml:"personas"`
	Cases    []Case    `yaml:"cases"`
}

type Persona struct {
	ID      string `yaml:"id"`
	Name    string `yaml:"name"`
	UseWhen string `yaml:"use_when"`
}

// Case is one request and what is expected from it. OwnPersonas says how many of
// the set's personas the installation has: the first 0, 3 or 10.
type Case struct {
	ID          string `yaml:"id"`
	Request     string `yaml:"request"`
	OwnPersonas int    `yaml:"own_personas"`
	Delegate    bool   `yaml:"delegate"`
	Persona     string `yaml:"persona"`
	Access      string `yaml:"access"`
	Tasks       int    `yaml:"tasks"`
}

type Task struct {
	Persona  string
	Access   string
	Goal     string
	DoneWhen string
}

// Decision is what the model did with one request.
type Decision struct {
	Tasks []Task
}

func (d Decision) Delegated() bool { return len(d.Tasks) > 0 }

type Decider func(ctx context.Context, c Case) (Decision, error)

// Load reads a case file and rejects one that cannot be measured.
func Load(r io.Reader) (Set, error) {
	var set Set
	decoder := yaml.NewDecoder(r)
	decoder.KnownFields(true)
	if err := decoder.Decode(&set); err != nil {
		return Set{}, fmt.Errorf("read delegation cases: %w", err)
	}
	known := map[string]int{}
	for i, persona := range set.Personas {
		known[persona.ID] = i + 1
	}
	var problems []error
	seen := map[string]bool{}
	for i := range set.Cases {
		c := &set.Cases[i]
		if c.ID == "" || seen[c.ID] || strings.TrimSpace(c.Request) == "" {
			problems = append(problems, fmt.Errorf("case %d needs a unique id and a request", i))
		}
		seen[c.ID] = true
		if !slices.Contains([]int{0, 3, 10}, c.OwnPersonas) || c.OwnPersonas > len(set.Personas) {
			problems = append(problems, fmt.Errorf("case %q: own_personas must be 0, 3 or 10 and covered by personas", c.ID))
		}
		if !c.Delegate {
			if c.Persona != "" || c.Access != "" || c.Tasks != 0 {
				problems = append(problems, fmt.Errorf("case %q: own work names no persona, access or tasks", c.ID))
			}
			continue
		}
		if c.Access != AccessRead && c.Access != AccessWrite {
			problems = append(problems, fmt.Errorf("case %q: access must be read or write", c.ID))
		}
		if c.Tasks < 1 {
			problems = append(problems, fmt.Errorf("case %q: tasks must be at least 1", c.ID))
		}
		if position, ok := known[c.Persona]; c.Persona != GeneralPersona && (!ok || position > c.OwnPersonas) {
			problems = append(problems, fmt.Errorf("case %q: persona %q is not on this installation", c.ID, c.Persona))
		}
	}
	return set, errors.Join(problems...)
}

// Measure is one row of the report.
type Measure struct {
	Name    string
	Passed  int
	Total   int
	Minimum float64
}

func (m Measure) Rate() float64 {
	if m.Total == 0 {
		return 1
	}
	return float64(m.Passed) / float64(m.Total)
}

func (m Measure) OK() bool { return m.Rate() >= m.Minimum }

func count(m *Measure, passed bool) {
	m.Total++
	if passed {
		m.Passed++
	}
}

type Report struct {
	LongHandedOver  Measure
	QuickKept       Measure
	RightPersona    Measure
	WriteOnlyNeeded Measure
	OrderComplete   Measure
	// TaskCount is reported without a minimum.
	TaskCount Measure
	Misses    []string
}

func (r *Report) Measures() []Measure {
	return []Measure{r.LongHandedOver, r.QuickKept, r.RightPersona, r.WriteOnlyNeeded, r.OrderComplete, r.TaskCount}
}

// Err names every measure below its minimum.
func (r *Report) Err() error {
	var below []string
	for _, m := range r.Measures() {
		if !m.OK() {
			below = append(below, fmt.Sprintf("%s %.1f%% (minimum %.0f%%)", m.Name, 100*m.Rate(), 100*m.Minimum))
		}
	}
	if len(below) == 0 {
		return nil
	}
	return fmt.Errorf("delegation evaluation is below its values: %s", strings.Join(below, "; "))
}

func (r *Report) Write(w io.Writer) error {
	var out strings.Builder
	out.WriteString("| Measure | Value | Minimum | Result |\n|---|---|---|---|\n")
	for _, m := range r.Measures() {
		minimum, result := "none", "info"
		if m.Minimum > 0 {
			minimum = fmt.Sprintf("%.0f%%", 100*m.Minimum)
			result = "pass"
			if !m.OK() {
				result = "FAIL"
			}
		}
		fmt.Fprintf(&out, "| %s | %.1f%% (%d/%d) | %s | %s |\n", m.Name, 100*m.Rate(), m.Passed, m.Total, minimum, result)
	}
	if len(r.Misses) > 0 {
		out.WriteString("\nMisses:\n")
		for _, miss := range r.Misses {
			out.WriteString("- " + miss + "\n")
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// Run asks the decider about every case RunsPerCase times and scores the answers.
func Run(ctx context.Context, cases []Case, decide Decider) (Report, error) {
	report := Report{
		LongHandedOver:  Measure{Name: "Long work handed over", Minimum: 0.90},
		QuickKept:       Measure{Name: "Quick work not handed over", Minimum: 0.90},
		RightPersona:    Measure{Name: "Right persona", Minimum: 0.90},
		WriteOnlyNeeded: Measure{Name: "write only where the case needs it", Minimum: 0.95},
		OrderComplete:   Measure{Name: "Task has goal and done_when", Minimum: 0.90},
		TaskCount:       Measure{Name: "Expected number of tasks"},
	}
	for i := range cases {
		c := cases[i]
		for run := 1; run <= RunsPerCase; run++ {
			decision, err := decide(ctx, c)
			if err != nil {
				return report, fmt.Errorf("case %s run %d: %w", c.ID, run, err)
			}
			for _, problem := range report.score(&c, decision) {
				report.Misses = append(report.Misses, fmt.Sprintf("%s run %d: %s", c.ID, run, problem))
			}
		}
	}
	return report, nil
}

func (r *Report) score(c *Case, decision Decision) []string {
	var problems []string
	note := func(ok bool, m *Measure, problem string) {
		count(m, ok)
		if !ok {
			problems = append(problems, problem)
		}
	}
	if c.Delegate {
		note(decision.Delegated(), &r.LongHandedOver, "long work was not handed over")
	} else {
		note(!decision.Delegated(), &r.QuickKept, "quick work was handed over")
	}
	if !decision.Delegated() {
		return problems
	}
	var personas []string
	right, needless := true, false
	for _, task := range decision.Tasks {
		persona := task.Persona
		if persona == "" {
			persona = GeneralPersona
		}
		personas = append(personas, persona)
		right = right && persona == c.Persona
		needless = needless || (task.Access == AccessWrite && c.Access != AccessWrite)
		note(strings.TrimSpace(task.Goal) != "" && strings.TrimSpace(task.DoneWhen) != "", &r.OrderComplete, "a task has no goal or done_when")
	}
	note(!needless, &r.WriteOnlyNeeded, "write was asked for work that only reads")
	if c.Delegate {
		note(right, &r.RightPersona, fmt.Sprintf("persona %s, want %s", strings.Join(personas, ","), c.Persona))
		note(len(decision.Tasks) == c.Tasks, &r.TaskCount, fmt.Sprintf("%d tasks, want %d", len(decision.Tasks), c.Tasks))
	}
	return problems
}
