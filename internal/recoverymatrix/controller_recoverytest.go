//go:build recoverytest

// Package recoverymatrix provides recovery-test-only action discovery and
// injection primitives shared by deterministic and promoted test tiers.
package recoverymatrix

import (
	"context"
	"errors"
	"sync"

	"github.com/awrenn/vm/internal/action"
)

const MaximumDiscoveryDepth = 3

type Phase string

const (
	Before Phase = "before"
	After  Phase = "after"
)

var ErrInjected = errors.New("injected action failure")

type Injection struct {
	Occurrence int
	Phase      Phase
	Err        error
}

type Event struct {
	Occurrence  int
	Description string
	Phase       Phase
	Failed      bool
}

type Controller struct {
	mu        sync.Mutex
	injection Injection
	next      int
	active    []Event
	events    []Event
}

func NewRecorder() *Controller { return &Controller{} }

func NewInjector(injection Injection) *Controller {
	if injection.Err == nil {
		injection.Err = ErrInjected
	}
	return &Controller{injection: injection}
}

func (c *Controller) Before(_ context.Context, description string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	event := Event{Occurrence: c.next, Description: description, Phase: Before}
	c.events = append(c.events, event)
	if c.injection.Occurrence == event.Occurrence && c.injection.Phase == Before {
		return c.injection.Err
	}
	c.active = append(c.active, event)
	return nil
}

func (c *Controller) After(_ context.Context, description string, outcome action.Outcome) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	occurrence := c.popActive(description)
	c.events = append(c.events, Event{
		Occurrence: occurrence, Description: description, Phase: After, Failed: outcome.Failed,
	})
	if c.injection.Occurrence == occurrence && c.injection.Phase == After {
		return c.injection.Err
	}
	return nil
}

func (c *Controller) Plan() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	plan := make([]string, 0, c.next)
	for _, event := range c.events {
		if event.Phase == Before {
			plan = append(plan, event.Description)
		}
	}
	return plan
}

func (c *Controller) Events() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events...)
}

func (c *Controller) popActive(description string) int {
	for index := len(c.active) - 1; index >= 0; index-- {
		if c.active[index].Description != description {
			continue
		}
		occurrence := c.active[index].Occurrence
		c.active = append(c.active[:index], c.active[index+1:]...)
		return occurrence
	}
	return 0
}
