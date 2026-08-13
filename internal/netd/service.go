package netd

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

var interfacePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,15}$`)

type Runner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

type Service struct{ Runner Runner }

func New() Service { return Service{Runner: ExecRunner{}} }

func (s Service) Prepare(ctx context.Context, bridge, tap string, uid, mtu int) error {
	if err := validate(bridge, "vmb"); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	if err := validate(tap, "vmt"); err != nil {
		return fmt.Errorf("tap: %w", err)
	}
	if uid < 0 {
		return fmt.Errorf("UID must be non-negative")
	}
	if mtu < 576 || mtu > 65535 {
		return fmt.Errorf("MTU must be between 576 and 65535")
	}
	bridgeExists, err := s.linkExists(ctx, bridge)
	if err != nil {
		return err
	}
	if !bridgeExists {
		if err := s.run(ctx, "ip", "link", "add", bridge, "type", "bridge"); err != nil {
			return err
		}
	}
	if err := s.run(ctx, "ip", "link", "set", "dev", bridge, "mtu", strconv.Itoa(mtu), "up"); err != nil {
		return err
	}
	tapExists, err := s.linkExists(ctx, tap)
	if err != nil {
		return err
	}
	if !tapExists {
		if err := s.run(ctx, "ip", "tuntap", "add", "dev", tap, "mode", "tap", "user", strconv.Itoa(uid)); err != nil {
			return err
		}
	}
	return s.run(ctx, "ip", "link", "set", "dev", tap, "mtu", strconv.Itoa(mtu), "master", bridge, "up")
}

func (s Service) Release(ctx context.Context, tap string) error {
	if err := validate(tap, "vmt"); err != nil {
		return fmt.Errorf("tap: %w", err)
	}
	exists, err := s.linkExists(ctx, tap)
	if err != nil || !exists {
		return err
	}
	return s.run(ctx, "ip", "link", "delete", tap)
}

func (s Service) DeleteBridge(ctx context.Context, bridge string) error {
	if err := validate(bridge, "vmb"); err != nil {
		return fmt.Errorf("bridge: %w", err)
	}
	exists, err := s.linkExists(ctx, bridge)
	if err != nil || !exists {
		return err
	}
	return s.run(ctx, "ip", "link", "delete", bridge)
}

func (s Service) linkExists(ctx context.Context, name string) (bool, error) {
	output, err := s.Runner.Run(ctx, "ip", "link", "show", "dev", name)
	if err == nil {
		return true, nil
	}
	message := string(output)
	if strings.Contains(message, "does not exist") || strings.Contains(message, "Cannot find device") {
		return false, nil
	}
	return false, fmt.Errorf("inspect interface %q: %w: %s", name, err, output)
}

func (s Service) run(ctx context.Context, name string, args ...string) error {
	output, err := s.Runner.Run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, output)
	}
	return nil
}

func validate(name, prefix string) error {
	if !interfacePattern.MatchString(name) {
		return errors.New("invalid interface name")
	}
	if !strings.HasPrefix(name, prefix) {
		return fmt.Errorf("interface must begin with %q", prefix)
	}
	return nil
}
