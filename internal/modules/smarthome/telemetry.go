package smarthome

import "sync"

type Metrics struct {
	mu           sync.Mutex
	eventsTotal  map[string]int64
	actuateTotal map[string]int64
	wsOnline     int64
	wsReconnects map[string]int64
	escalations  map[string]int64
}

func NewMetrics() *Metrics {
	return &Metrics{
		eventsTotal:  make(map[string]int64),
		actuateTotal: make(map[string]int64),
		wsReconnects: make(map[string]int64),
		escalations:  make(map[string]int64),
	}
}

func (m *Metrics) IncEvent(outcome EventOutcome, domain string, hazard HazardClass) {
	if m == nil {
		return
	}
	key := string(outcome) + "|" + domain + "|" + string(hazard)
	m.mu.Lock()
	m.eventsTotal[key]++
	m.mu.Unlock()
}

func (m *Metrics) IncActuation(op string, hazard HazardClass, outcome string) {
	if m == nil {
		return
	}
	key := op + "|" + string(hazard) + "|" + outcome
	m.mu.Lock()
	m.actuateTotal[key]++
	m.mu.Unlock()
}

func (m *Metrics) SetWSOnline(online bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if online {
		m.wsOnline = 1
	} else {
		m.wsOnline = 0
	}
	m.mu.Unlock()
}

func (m *Metrics) IncWSReconnect(reason string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.wsReconnects[reason]++
	m.mu.Unlock()
}

func (m *Metrics) IncEscalation(outcome string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.escalations[outcome]++
	m.mu.Unlock()
}

func (m *Metrics) EscalationCount(outcome string) int64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.escalations[outcome]
}
