// Package dryrun provides a deterministic AppArmor implementation.
package dryrun

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/awrenn/vm/internal/clients/apparmor"
)

type EffectPoint string

const (
	BeforeEffect EffectPoint = "before"
	AfterEffect  EffectPoint = "after"
)

type Fault struct {
	Occurrence int
	Point      EffectPoint
	Err        error
}
type Client struct {
	mu        sync.Mutex
	available bool
	actions   []apparmor.Action
	loaded    map[string]bool
	faults    []Fault
	calls     int
}

var _ apparmor.Client = (*Client)(nil)

func New() *Client                        { return &Client{available: true, loaded: make(map[string]bool)} }
func (c *Client) Available() bool         { c.mu.Lock(); defer c.mu.Unlock(); return c.available }
func (c *Client) SetAvailable(value bool) { c.mu.Lock(); defer c.mu.Unlock(); c.available = value }
func (c *Client) Actions() []apparmor.Action {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]apparmor.Action(nil), c.actions...)
}
func (c *Client) Loaded() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make(map[string]bool, len(c.loaded))
	for path, value := range c.loaded {
		result[path] = value
	}
	return result
}
func (c *Client) AddFault(fault Fault) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if fault.Occurrence < 1 {
		fault.Occurrence = 1
	}
	if fault.Point == "" {
		fault.Point = BeforeEffect
	}
	if fault.Err == nil {
		fault.Err = errors.New("injected AppArmor failure")
	}
	c.faults = append(c.faults, fault)
}
func (c *Client) Reload(ctx context.Context, profile string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.calls++
	sequence := len(c.actions) + 1
	c.actions = append(c.actions, apparmor.Action{Sequence: sequence, Operation: apparmor.OperationReload, Profile: profile, At: time.Date(2000, 1, 1, 0, 0, sequence, 0, time.UTC)})
	fault := c.fault()
	if fault.found && fault.value.Point == BeforeEffect {
		return fault.value.Err
	}
	c.loaded[profile] = true
	if fault.found && fault.value.Point == AfterEffect {
		return fault.value.Err
	}
	return nil
}

type selectedFault struct {
	value Fault
	found bool
}

func (c *Client) fault() selectedFault {
	for _, fault := range c.faults {
		if fault.Occurrence == c.calls {
			return selectedFault{value: fault, found: true}
		}
	}
	return selectedFault{}
}
