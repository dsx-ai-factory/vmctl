package probe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/awrenn/vm/internal/diagnostic"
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
			return r.observation(machine, kind, domain.ProbeUnhealthy, probeContextReason(ctx), nil)
		}
	}
	return observation
}

func (r Runner) Wait(ctx context.Context, machine domain.Machine, kind string) (domain.ProbeObservation, error) {
	spec := selectedSpec(machine.Probes, kind)
	if spec == nil {
		observation := r.observation(machine, kind, domain.ProbeUnknown, "no "+kind+" probe registered", nil)
		hint := ""
		if kind == "readiness" {
			hint = "configure a readiness probe or omit '--wait-ready'"
		}
		return observation, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine has no " + kind + " probe", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Hint: hint}
	}
	requiredReboots := spec.Reboots
	if requiredReboots == 0 && spec.Provider == "ssh" && machine.BootOnceNetwork {
		requiredReboots = 1
	}
	seenReady, online, reboots := false, false, 0
	for {
		observation := r.Check(ctx, machine, kind)
		if observation.Status == domain.ProbeUnavailable {
			return observation, unavailableCheckError(machine, kind, spec.Provider, observation.Detail)
		}
		if spec.Provider == "cloud-init" && observation.Status == domain.ProbeUnhealthy && observation.Detail == "cloud-init failure marker received" {
			return observation, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "cloud-init reported a readiness failure", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Hint: "inspect the machine console or cloud-init logs"}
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
			observation = r.observation(machine, kind, domain.ProbeUnhealthy, probeContextReason(ctx), nil)
			summary := "machine did not become " + map[string]string{"readiness": "ready", "health": "healthy"}[kind] + " before the timeout"
			return observation, &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: summary, Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "provider", Value: spec.Provider}, {Label: "last status", Value: observation.Detail}}, Hint: fmt.Sprintf("run 'vm health %s' and inspect the machine console", machine.Name), Cause: ctx.Err()}
		}
	}
}

func unavailableCheckError(machine domain.Machine, kind, provider, reason string) error {
	return &diagnostic.Error{
		Code:    diagnostic.CodeUnavailable,
		Summary: "machine " + kind + " could not be checked",
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "check", Value: probeProviderName(provider)},
			{Label: "reason", Value: reason},
		},
		Hint: unavailableCheckHint(machine.Name, kind, provider, reason),
	}
}

func probeProviderName(provider string) string {
	switch provider {
	case "ssh":
		return "SSH"
	case "http":
		return "HTTP"
	case "guest-agent":
		return "QEMU guest agent"
	case "cloud-init":
		return "cloud-init"
	default:
		return provider
	}
}

func unavailableCheckHint(machine, kind, provider, reason string) string {
	if provider == "ssh" {
		switch reason {
		case "managed SSH identity is unavailable":
			return "check access to the vm state directory and retry"
		case "vm executable could not be located":
			return "retry using the repository-built vm executable"
		case "SSH probe has no user":
			return "configure an SSH user for the " + kind + " check and retry"
		case "SSH client could not be started":
			return "verify that an OpenSSH client is installed and executable, then retry"
		}
	}
	if strings.HasPrefix(reason, "provider ") && strings.HasSuffix(reason, " is not installed") {
		return "use a vm build that supports the configured " + provider + " check"
	}
	switch provider {
	case "guest-agent":
		return fmt.Sprintf("run 'vm inspect %s' to check the guest-agent transport", machine)
	case "cloud-init":
		return fmt.Sprintf("run 'vm inspect %s' and inspect the machine console", machine)
	case "http":
		return "check the configured HTTP endpoint and retry"
	case "ssh":
		return "check the local SSH client and " + kind + " configuration, then retry"
	default:
		return "resolve the " + kind + " check failure and retry"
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

func connectionReason(ctx context.Context, err error) string {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return probeContextReason(ctx)
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection refused"
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return "connection timed out"
	}
	return "connection unavailable"
}

func probeContextReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.Canceled) {
		return "probe canceled"
	}
	return "probe timed out"
}
