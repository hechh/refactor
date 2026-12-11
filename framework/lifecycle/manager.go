package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type registration struct {
	name      string
	component Component
}

// Manager starts a fixed registration list once and unwinds only the started prefix.
type Manager struct {
	mu         sync.Mutex
	entries    []registration
	hasRun     bool
	stopBudget time.Duration
}

// NewManager gives each component its own bounded cleanup context.
func NewManager(stopBudget time.Duration) *Manager {
	return &Manager{stopBudget: stopBudget}
}

// Register appends a dependency-ordered component before Run freezes the list.
func (m *Manager) Register(component Component) error {
	if component == nil {
		return errors.New("INVALID_COMPONENT: nil component")
	}
	name := strings.TrimSpace(component.Name())
	if name == "" {
		return errors.New("INVALID_COMPONENT: empty name")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hasRun {
		return errors.New("INVALID_COMPONENT: registration is closed")
	}
	for _, entry := range m.entries {
		if entry.name == name {
			return fmt.Errorf("INVALID_COMPONENT: duplicate component %q", name)
		}
	}
	m.entries = append(m.entries, registration{name: name, component: component})
	return nil
}

// Run waits for cancellation, a process signal or a fatal runtime result before cleanup.
func (m *Manager) Run(ctx context.Context, fatal <-chan error) error {
	entries, err := m.freeze()
	if err != nil {
		return err
	}
	runtimeCtx, detachSignal := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer detachSignal()
	started, runErr := startAll(runtimeCtx, entries)
	if runErr == nil {
		select {
		case <-runtimeCtx.Done():
		case runErr = <-fatal:
		}
	}
	return errors.Join(runErr, m.stopAll(context.WithoutCancel(ctx), started))
}

// freeze captures the registration state without holding a lock while calling components.
func (m *Manager) freeze() ([]registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hasRun || m.stopBudget <= 0 {
		return nil, errors.New("INVALID_COMPONENT: run already started or cleanup timeout is not positive")
	}
	m.hasRun = true
	return m.entries, nil
}

// startAll returns the successful prefix so failed components retain responsibility for their own cleanup.
func startAll(ctx context.Context, entries []registration) ([]registration, error) {
	for i, entry := range entries {
		if ctx.Err() != nil {
			return entries[:i], ctx.Err()
		}
		if err := entry.component.Start(ctx); err != nil {
			return entries[:i], fmt.Errorf("COMPONENT_START_FAILED %q: %w", entry.name, err)
		}
	}
	return entries, nil
}

// stopAll keeps the reverse teardown order even if an earlier Stop exhausts its budget.
func (m *Manager) stopAll(ctx context.Context, entries []registration) error {
	var failures []error
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		bounded, cancel := context.WithTimeout(ctx, m.stopBudget)
		err := entry.component.Stop(bounded)
		if err == nil {
			err = bounded.Err()
		}
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("COMPONENT_STOP_FAILED %q: %w", entry.name, err))
		}
	}
	return errors.Join(failures...)
}
