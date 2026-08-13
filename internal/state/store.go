package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

var (
	ErrNameExists     = errors.New("machine name already exists")
	ErrNetworkExists  = errors.New("network name already exists")
	ErrNetworkInUse   = errors.New("network is in use")
	ErrMachineRunning = errors.New("machine must be stopped before it can be destroyed")
	ErrCIDExists      = errors.New("machine vsock CID already exists")
	ErrMACExists      = errors.New("machine MAC address already exists on network")
)

type catalog struct {
	Version  int              `json:"version"`
	Machines []domain.Machine `json:"machines"`
	Networks []domain.Network `json:"networks"`
	Images   []domain.Image   `json:"images"`
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) AddImage(image domain.Image) error {
	return s.withLock(true, func(c *catalog) error {
		for index, existing := range c.Images {
			if existing.Tag == image.Tag {
				c.Images[index] = image
				return nil
			}
		}
		c.Images = append(c.Images, image)
		return nil
	})
}

func (s *Store) ListImages() ([]domain.Image, error) {
	var images []domain.Image
	err := s.withLock(false, func(c *catalog) error {
		images = append(images, c.Images...)
		return nil
	})
	sort.Slice(images, func(i, j int) bool { return images[i].CreatedAt.Before(images[j].CreatedAt) })
	return images, err
}

func (s *Store) ResolveImage(target string) (domain.Image, error) {
	var result domain.Image
	err := s.withLock(false, func(c *catalog) error {
		items := make([]identifier.Candidate, 0, len(c.Images))
		for _, image := range c.Images {
			items = append(items, identifier.Candidate{ID: image.ID, Name: image.Tag})
		}
		candidate, err := identifier.Resolve(target, items)
		if err != nil {
			return err
		}
		for _, image := range c.Images {
			if image.ID == candidate.ID {
				result = image
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) AddNetwork(network domain.Network) error {
	return s.withLock(true, func(c *catalog) error {
		for _, existing := range c.Networks {
			if existing.Name == network.Name {
				return fmt.Errorf("%w: %q", ErrNetworkExists, network.Name)
			}
		}
		c.Networks = append(c.Networks, network)
		return nil
	})
}

func (s *Store) EnsureDefaultNetwork(network domain.Network) (domain.Network, error) {
	var result domain.Network
	err := s.withLock(true, func(c *catalog) error {
		for _, existing := range c.Networks {
			if existing.Name == "default" {
				result = existing
				return nil
			}
		}
		result = network
		c.Networks = append(c.Networks, network)
		return nil
	})
	return result, err
}

func (s *Store) ListNetworks() ([]domain.Network, error) {
	var networks []domain.Network
	err := s.withLock(false, func(c *catalog) error {
		networks = append(networks, c.Networks...)
		return nil
	})
	sort.Slice(networks, func(i, j int) bool { return networks[i].CreatedAt.Before(networks[j].CreatedAt) })
	return networks, err
}

func (s *Store) ResolveNetwork(target string) (domain.Network, error) {
	var result domain.Network
	err := s.withLock(false, func(c *catalog) error {
		items := make([]identifier.Candidate, 0, len(c.Networks))
		for _, network := range c.Networks {
			items = append(items, identifier.Candidate{ID: network.ID, Name: network.Name})
		}
		candidate, err := identifier.Resolve(target, items)
		if err != nil {
			return err
		}
		for _, network := range c.Networks {
			if network.ID == candidate.ID {
				result = network
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) RemoveNetwork(target string) (domain.Network, error) {
	var removed domain.Network
	err := s.withLock(true, func(c *catalog) error {
		items := make([]identifier.Candidate, 0, len(c.Networks))
		for _, network := range c.Networks {
			items = append(items, identifier.Candidate{ID: network.ID, Name: network.Name})
		}
		candidate, err := identifier.Resolve(target, items)
		if err != nil {
			return err
		}
		for index, network := range c.Networks {
			if network.ID != candidate.ID {
				continue
			}
			for _, machine := range c.Machines {
				if machine.Network == network.Name {
					return fmt.Errorf("%w: machine %q uses %q", ErrNetworkInUse, machine.Name, network.Name)
				}
			}
			removed = network
			c.Networks = append(c.Networks[:index], c.Networks[index+1:]...)
			return nil
		}
		return identifier.ErrNotFound
	})
	return removed, err
}

type Store struct {
	dir string
}

func New(dir string) *Store { return &Store{dir: dir} }

func DefaultDir() (string, error) {
	if dir := os.Getenv("VM_STATE_DIR"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(base, "vm"), nil
}

func (s *Store) List() ([]domain.Machine, error) {
	var machines []domain.Machine
	err := s.withLock(false, func(c *catalog) error {
		machines = append(machines, c.Machines...)
		return nil
	})
	sort.Slice(machines, func(i, j int) bool { return machines[i].CreatedAt.Before(machines[j].CreatedAt) })
	return machines, err
}

func (s *Store) Add(machine domain.Machine) error {
	return s.withLock(true, func(c *catalog) error {
		for _, existing := range c.Machines {
			if existing.Name == machine.Name {
				return fmt.Errorf("%w: %q", ErrNameExists, machine.Name)
			}
			if machine.VsockCID != 0 && existing.VsockCID == machine.VsockCID {
				return fmt.Errorf("%w: %d", ErrCIDExists, machine.VsockCID)
			}
			if machine.MAC != "" && existing.Network == machine.Network && existing.MAC == machine.MAC {
				return fmt.Errorf("%w: %s on %q", ErrMACExists, machine.MAC, machine.Network)
			}
		}
		c.Machines = append(c.Machines, machine)
		return nil
	})
}

func (s *Store) Clone(target string, clone domain.Machine) (domain.Machine, error) {
	var result domain.Machine
	err := s.withLock(true, func(c *catalog) error {
		candidate, err := identifier.Resolve(target, candidates(c.Machines))
		if err != nil {
			return err
		}
		for _, existing := range c.Machines {
			if existing.Name == clone.Name {
				return fmt.Errorf("%w: %q", ErrNameExists, clone.Name)
			}
			if clone.VsockCID != 0 && existing.VsockCID == clone.VsockCID {
				return fmt.Errorf("%w: %d", ErrCIDExists, clone.VsockCID)
			}
		}
		for _, source := range c.Machines {
			if source.ID == candidate.ID {
				if source.State != domain.MachineStopped {
					return fmt.Errorf("%w: %q is %s", ErrMachineRunning, source.Name, source.State)
				}
				result = source
				result.ID = clone.ID
				result.Name = clone.Name
				result.MAC = clone.MAC
				result.VsockCID = clone.VsockCID
				if clone.DiskPath != "" {
					result.DiskPath = clone.DiskPath
				}
				result.State = domain.MachineStopped
				result.Runtime = nil
				result.CreatedAt = clone.CreatedAt
				c.Machines = append(c.Machines, result)
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) Update(target string, update func(*domain.Machine) error) (domain.Machine, error) {
	var result domain.Machine
	err := s.withLock(true, func(c *catalog) error {
		candidate, err := identifier.Resolve(target, candidates(c.Machines))
		if err != nil {
			return err
		}
		for index := range c.Machines {
			if c.Machines[index].ID == candidate.ID {
				if err := update(&c.Machines[index]); err != nil {
					return err
				}
				result = c.Machines[index]
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) Resolve(target string) (domain.Machine, error) {
	var resolved domain.Machine
	err := s.withLock(false, func(c *catalog) error {
		candidate, err := identifier.Resolve(target, candidates(c.Machines))
		if err != nil {
			return err
		}
		for _, machine := range c.Machines {
			if machine.ID == candidate.ID {
				resolved = machine
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return resolved, err
}

func (s *Store) Remove(target string) (domain.Machine, error) {
	var removed domain.Machine
	err := s.withLock(true, func(c *catalog) error {
		candidate, err := identifier.Resolve(target, candidates(c.Machines))
		if err != nil {
			return err
		}
		for index, machine := range c.Machines {
			if machine.ID == candidate.ID {
				if machine.State != domain.MachineStopped {
					return fmt.Errorf("%w: %q is %s", ErrMachineRunning, machine.Name, machine.State)
				}
				removed = machine
				c.Machines = append(c.Machines[:index], c.Machines[index+1:]...)
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return removed, err
}

// ReconcileRuntimes atomically clears runtime records that still match a stale
// snapshot inspected by the caller. Matching the PID file prevents an older
// reconciliation pass from stopping a machine that has since been restarted.
func (s *Store) ReconcileRuntimes(stale map[string]string) ([]domain.Machine, error) {
	var reconciled []domain.Machine
	err := s.withLock(true, func(c *catalog) error {
		for index := range c.Machines {
			machine := &c.Machines[index]
			pidFile, ok := stale[machine.ID]
			if !ok || machine.Runtime == nil || machine.Runtime.PIDFile != pidFile || machine.State == domain.MachineStopped {
				continue
			}
			reconciled = append(reconciled, *machine)
			machine.State = domain.MachineStopped
			machine.Runtime = nil
		}
		return nil
	})
	return reconciled, err
}

func candidates(machines []domain.Machine) []identifier.Candidate {
	result := make([]identifier.Candidate, 0, len(machines))
	for _, machine := range machines {
		result = append(result, identifier.Candidate{ID: machine.ID, Name: machine.Name})
	}
	return result
}

func (s *Store) withLock(write bool, fn func(*catalog) error) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, "state.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open state lock: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock state: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) //nolint:errcheck

	c, err := s.load()
	if err != nil {
		return err
	}
	if err := fn(&c); err != nil {
		return err
	}
	if write {
		return s.save(c)
	}
	return nil
}

func (s *Store) load() (catalog, error) {
	c := catalog{Version: 1, Machines: []domain.Machine{}, Networks: []domain.Network{}, Images: []domain.Image{}}
	data, err := os.ReadFile(filepath.Join(s.dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("read state: %w", err)
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("decode state: %w", err)
	}
	if c.Version != 1 {
		return c, fmt.Errorf("unsupported state version %d", c.Version)
	}
	return c, nil
}

func (s *Store) save(c catalog) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".state-*.json")
	if err != nil {
		return fmt.Errorf("create temporary state: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("secure temporary state: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temporary state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temporary state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary state: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(s.dir, "state.json")); err != nil {
		return fmt.Errorf("replace state: %w", err)
	}
	return nil
}
