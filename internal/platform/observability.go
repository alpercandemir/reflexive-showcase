package platform

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
)

func NewLogger(w io.Writer) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
}

// Metrics tracks business and operational counters and renders Prometheus text exposition.
type Metrics struct {
	mu       sync.RWMutex
	counters map[string]int64
}

func NewMetrics() *Metrics {
	return &Metrics{
		counters: make(map[string]int64),
	}
}

func (m *Metrics) Inc(name string) {
	m.Add(name, 1)
}

func (m *Metrics) Add(name string, delta int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counters[name] += delta
}

func (m *Metrics) Get(name string) int64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.counters[name]
}

func (m *Metrics) RenderPrometheus() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]string, 0, len(m.counters))
	for k := range m.counters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "# TYPE %s counter\n%s %d\n", k, k, m.counters[k])
	}
	return b.String()
}

// FeatureFlags supports global switches and explicit cohort allowlists for staged rollouts.
type FeatureFlags struct {
	mu      sync.RWMutex
	global  map[string]bool
	cohorts map[string]map[string]bool
}

func NewFeatureFlags() *FeatureFlags {
	return &FeatureFlags{
		global:  make(map[string]bool),
		cohorts: make(map[string]map[string]bool),
	}
}

func (f *FeatureFlags) SetGlobal(flag string, enabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.global[flag] = enabled
}

func (f *FeatureFlags) AllowCohort(flag, tenantID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cohorts[flag] == nil {
		f.cohorts[flag] = make(map[string]bool)
	}
	f.cohorts[flag][tenantID] = true
}

func (f *FeatureFlags) RevokeCohort(flag, tenantID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cohorts[flag] != nil {
		delete(f.cohorts[flag], tenantID)
	}
}

func (f *FeatureFlags) IsEnabled(flag, tenantID string) bool {
	if f == nil {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.global[flag] {
		return true
	}
	if set, ok := f.cohorts[flag]; ok && set[tenantID] {
		return true
	}
	return false
}
