package probe

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/awrenn/vm/internal/domain"
)

const maxDetail = 4096

type Provider interface {
	Check(context.Context, domain.Machine, domain.ProbeSpec) domain.ProbeObservation
}

type Runner struct {
	Providers map[string]Provider
	Now       func() time.Time
}

func (r Runner) Check(ctx context.Context, machine domain.Machine, kind string) domain.ProbeObservation {
	spec := selectedSpec(machine.Probes, kind)
	if spec == nil {
		return r.observation(machine, kind, domain.ProbeUnknown, "no "+kind+" probe registered", nil)
	}
	provider, ok := r.Providers[spec.Provider]
	if !ok {
		return r.observation(machine, kind, domain.ProbeUnavailable, "provider "+spec.Provider+" is not installed", nil)
	}
	var observation domain.ProbeObservation
	for attempt := 1; attempt <= spec.Attempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, spec.Timeout.Duration())
		observation = provider.Check(attemptCtx, machine, *spec)
		cancel()
		observation.Kind = kind
		observation.ObservedAt = r.now()
		if machine.Runtime != nil {
			observation.BootID = machine.Runtime.BootID
		}
		observation.Detail = bounded(observation.Detail)
		if observation.Status == domain.ProbeHealthy || observation.Status == domain.ProbeUnavailable || attempt == spec.Attempts {
			return observation
		}
		if !waitInterval(ctx, spec.Interval.Duration()) {
			return r.observation(machine, kind, domain.ProbeUnhealthy, ctx.Err().Error(), nil)
		}
	}
	return observation
}

func (r Runner) Wait(ctx context.Context, machine domain.Machine, kind string) (domain.ProbeObservation, error) {
	spec := selectedSpec(machine.Probes, kind)
	if spec == nil {
		observation := r.observation(machine, kind, domain.ProbeUnknown, "no "+kind+" probe registered", nil)
		return observation, fmt.Errorf("machine %q has no %s probe", machine.Name, kind)
	}
	requiredReboots := spec.Reboots
	if requiredReboots == 0 && spec.Provider == "ssh" && machine.BootOnceNetwork {
		requiredReboots = 1
	}
	seenReady, online, reboots := false, false, 0
	for {
		observation := r.Check(ctx, machine, kind)
		if observation.Status == domain.ProbeUnavailable {
			return observation, fmt.Errorf("machine %q %s probe unavailable: %s", machine.Name, kind, observation.Detail)
		}
		if spec.Provider == "cloud-init" && observation.Status == domain.ProbeUnhealthy && observation.Detail == "cloud-init failure marker received" {
			return observation, fmt.Errorf("machine %q cloud-init readiness failed", machine.Name)
		}
		if observation.Status == domain.ProbeHealthy {
			if kind != "readiness" || spec.Provider != "ssh" || requiredReboots == 0 || reboots >= requiredReboots {
				return observation, nil
			}
			seenReady, online = true, true
		} else if seenReady && online {
			reboots++
			online = false
		}
		if !waitInterval(ctx, spec.Interval.Duration()) {
			observation = r.observation(machine, kind, domain.ProbeUnhealthy, ctx.Err().Error(), nil)
			return observation, fmt.Errorf("wait for machine %q %s: %w", machine.Name, kind, ctx.Err())
		}
	}
}

func selectedSpec(registration *domain.ProbeRegistration, kind string) *domain.ProbeSpec {
	if registration == nil {
		return nil
	}
	if kind == "health" {
		return registration.Health
	}
	return registration.Readiness
}

func (r Runner) observation(machine domain.Machine, kind string, status domain.ProbeStatus, detail string, exitCode *int) domain.ProbeObservation {
	observation := domain.ProbeObservation{Kind: kind, Status: status, ObservedAt: r.now(), Detail: bounded(detail), ExitCode: exitCode}
	if machine.Runtime != nil {
		observation.BootID = machine.Runtime.BootID
	}
	return observation
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func waitInterval(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func bounded(value string) string {
	return BoundDetail(value)
}

func BoundDetail(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= maxDetail {
		return value
	}
	const suffix = "…"
	value = value[:maxDetail-len(suffix)]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + suffix
}
