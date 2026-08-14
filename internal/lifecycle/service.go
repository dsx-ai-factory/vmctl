package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/state"
)

var ErrInvalidState = errors.New("invalid machine state")

type Service struct {
	Store   *state.Store
	Backend backend.VM
	Network network.Manager
}

func (s Service) Start(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineStopped {
		return domain.Machine{}, invalid(&machine, domain.MachineStopped)
	}

	var attachments []domain.NetworkAttachment
	if s.Network != nil {
		attachments, err = s.Network.Prepare(ctx, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	runtime, err := s.Backend.Start(ctx, machine, attachments)
	if err != nil {
		if s.Network != nil {
			_ = s.Network.Release(ctx, attachments)
		}
		return domain.Machine{}, err
	}

	running, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineStopped {
			return invalid(current, domain.MachineStopped)
		}
		current.Runtime = runtime
		current.State = domain.MachineRunning
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		_ = s.Backend.Stop(ctx, machine)
		if s.Network != nil {
			_ = s.Network.Release(ctx, attachments)
		}
		return domain.Machine{}, err
	}
	return running, nil
}

func (s Service) Stop(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
		return domain.Machine{}, fmt.Errorf("%w: machine %q is %s, want running or frozen", ErrInvalidState, machine.Name, machine.State)
	}
	if machine.State == domain.MachineFrozen {
		if err := s.Backend.Unfreeze(ctx, machine); err != nil {
			return domain.Machine{}, fmt.Errorf("resume before powerdown: %w", err)
		}
	}
	if err := s.Backend.Stop(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if s.Network != nil && machine.Runtime != nil {
		attachments := make([]domain.NetworkAttachment, 0, len(machine.Runtime.NICs))
		for _, nic := range machine.Runtime.NICs {
			attachments = append(attachments, domain.NetworkAttachment{
				NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: machine.Runtime.NamespacePID,
			})
		}
		if err := s.Network.Release(ctx, attachments); err != nil {
			return domain.Machine{}, err
		}
	}
	return s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineRunning && current.State != domain.MachineFrozen {
			return fmt.Errorf("%w: machine %q changed to %s while stopping", ErrInvalidState, current.Name, current.State)
		}
		current.State = domain.MachineStopped
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
}

func (s Service) Kill(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
		return domain.Machine{}, fmt.Errorf("%w: machine %q is %s, want running or frozen", ErrInvalidState, machine.Name, machine.State)
	}
	if err := s.Backend.Kill(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if s.Network != nil && machine.Runtime != nil {
		attachments := make([]domain.NetworkAttachment, 0, len(machine.Runtime.NICs))
		for _, nic := range machine.Runtime.NICs {
			attachments = append(attachments, domain.NetworkAttachment{NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: machine.Runtime.NamespacePID})
		}
		if err := s.Network.Release(ctx, attachments); err != nil {
			return domain.Machine{}, err
		}
	}
	return s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineRunning && current.State != domain.MachineFrozen {
			return fmt.Errorf("%w: machine %q changed to %s while killing", ErrInvalidState, current.Name, current.State)
		}
		current.State = domain.MachineStopped
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
}

func (s Service) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	return s.Store.Update(target, func(machine *domain.Machine) error {
		if machine.State != domain.MachineRunning {
			return invalid(machine, domain.MachineRunning)
		}
		if err := s.Backend.Freeze(ctx, *machine); err != nil {
			return err
		}
		machine.State = domain.MachineFrozen
		return nil
	})
}

func (s Service) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	return s.Store.Update(target, func(machine *domain.Machine) error {
		if machine.State != domain.MachineFrozen {
			return invalid(machine, domain.MachineFrozen)
		}
		if err := s.Backend.Unfreeze(ctx, *machine); err != nil {
			return err
		}
		machine.State = domain.MachineRunning
		return nil
	})
}

func invalid(machine *domain.Machine, want domain.MachineState) error {
	return fmt.Errorf("%w: machine %q is %s, want %s", ErrInvalidState, machine.Name, machine.State, want)
}
