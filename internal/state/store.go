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
	ErrMachineRunning = errors.New("machine must be stopped before it can be destroyed")
)

type catalog struct {
	Version  int              `json:"version"`
	Machines []domain.Machine `json:"machines"`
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
		}
		for _, source := range c.Machines {
			if source.ID == candidate.ID {
				result = source
				result.ID = clone.ID
				result.Name = clone.Name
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
	c := catalog{Version: 1, Machines: []domain.Machine{}}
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
