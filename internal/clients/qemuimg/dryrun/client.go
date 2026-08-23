// Package dryrun provides a deterministic, stateful qemu-img implementation
// for application and CLI integration tests. It never creates a disk image.
package dryrun

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/awrenn/vm/internal/action"
	"github.com/awrenn/vm/internal/clients/qemuimg"
)

type EffectPoint string

const (
	BeforeEffect EffectPoint = "before"
	AfterEffect  EffectPoint = "after"
)

type Fault struct {
	Operation  qemuimg.Operation
	Occurrence int
	Point      EffectPoint
	Err        error
}

type Artifact struct {
	Path          string
	Format        string
	BackingPath   string
	BackingFormat string
	Source        string
}

type Client struct {
	mu        sync.Mutex
	now       time.Time
	actions   []qemuimg.Action
	artifacts map[string]Artifact
	faults    []Fault
	calls     map[qemuimg.Operation]int
}

var _ qemuimg.Client = (*Client)(nil)

func New() *Client {
	return &Client{
		now:       time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		artifacts: make(map[string]Artifact), calls: make(map[qemuimg.Operation]int),
	}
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
		fault.Err = errors.New("injected qemu-img failure")
	}
	c.faults = append(c.faults, fault)
}

func (c *Client) Actions() []qemuimg.Action {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]qemuimg.Action, len(c.actions))
	for index, action := range c.actions {
		result[index] = cloneAction(action)
	}
	return result
}

func (c *Client) Artifacts() map[string]Artifact {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make(map[string]Artifact, len(c.artifacts))
	for path, artifact := range c.artifacts {
		result[path] = artifact
	}
	return result
}

func (c *Client) CreateOverlay(ctx context.Context, request qemuimg.OverlayRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	fault := c.begin(qemuimg.OperationCreateOverlay, &request, nil)
	return action.Do(ctx, "create QEMU image overlay", func() error {
		if err := fault.at(BeforeEffect); err != nil {
			return err
		}
		c.artifacts[request.Destination] = Artifact{
			Path: request.Destination, Format: request.Format,
			BackingPath: request.BackingPath, BackingFormat: request.BackingFormat,
		}
		return fault.at(AfterEffect)
	})
}

func (c *Client) Convert(ctx context.Context, request qemuimg.ConvertRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	fault := c.begin(qemuimg.OperationConvert, nil, &request)
	return action.Do(ctx, "convert QEMU image", func() error {
		if err := fault.at(BeforeEffect); err != nil {
			return err
		}
		c.artifacts[request.Destination] = Artifact{
			Path: request.Destination, Format: request.Format, Source: request.Source,
		}
		return fault.at(AfterEffect)
	})
}

type selectedFault struct {
	fault Fault
	found bool
}

func (f selectedFault) at(point EffectPoint) error {
	if f.found && f.fault.Point == point {
		return f.fault.Err
	}
	return nil
}

func (c *Client) begin(operation qemuimg.Operation, overlay *qemuimg.OverlayRequest, convert *qemuimg.ConvertRequest) selectedFault {
	c.calls[operation]++
	sequence := len(c.actions) + 1
	action := qemuimg.Action{Sequence: sequence, Operation: operation, At: c.now.Add(time.Duration(sequence) * time.Second)}
	if overlay != nil {
		copy := *overlay
		action.Overlay = &copy
	}
	if convert != nil {
		copy := *convert
		action.Convert = &copy
	}
	c.actions = append(c.actions, action)
	for _, fault := range c.faults {
		if fault.Operation == operation && fault.Occurrence == c.calls[operation] {
			return selectedFault{fault: fault, found: true}
		}
	}
	return selectedFault{}
}

func cloneAction(action qemuimg.Action) qemuimg.Action {
	if action.Overlay != nil {
		copy := *action.Overlay
		action.Overlay = &copy
	}
	if action.Convert != nil {
		copy := *action.Convert
		action.Convert = &copy
	}
	return action
}
