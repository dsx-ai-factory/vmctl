package network

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/macaddr"
	"github.com/awrenn/vm/internal/state"
	toolip "github.com/awrenn/vm/internal/tool/ip"
	toolwireguard "github.com/awrenn/vm/internal/tool/wireguard"
)

type namespaceRuntime struct {
	Store *state.Store
	IP    toolip.Client
}

type AttachmentService struct {
	*namespaceRuntime
}

type RuntimeServices struct {
	Attachments *AttachmentService
	Exports     *ExportRuntime
	Pairs       *PairRuntime
}

func NewRuntimeServices(store *state.Store) RuntimeServices {
	client := toolip.NewLive()
	return NewRuntimeServicesWithClients(store, client, toolwireguard.NewLive(client))
}

func NewRuntimeServicesWithClients(store *state.Store, client toolip.Client, wireguard toolwireguard.Client) RuntimeServices {
	runtime := &namespaceRuntime{Store: store, IP: client}
	return RuntimeServices{
		Attachments: &AttachmentService{namespaceRuntime: runtime},
		Exports:     &ExportRuntime{namespaceRuntime: runtime},
		Pairs:       &PairRuntime{namespaceRuntime: runtime, WireGuard: wireguard},
	}
}

func (m *namespaceRuntime) ipClient() toolip.Client {
	if m.IP == nil {
		m.IP = toolip.NewLive()
	}
	return m.IP
}

func (m *AttachmentService) Prepare(ctx context.Context, machine domain.Machine) (domain.NetworkAttachment, error) {
	attachment := domain.NetworkAttachment{AllowEgress: machine.AllowEgress}
	for index, nic := range machine.NICs {
		network, err := m.resolve(ctx, nic.NetworkName)
		if err != nil {
			m.cleanupPrepared(ctx, attachment.NICs)
			return domain.NetworkAttachment{}, err
		}
		anchor, holder, err := m.networkNamespace(ctx, network)
		if err != nil {
			m.cleanupPrepared(ctx, attachment.NICs)
			return domain.NetworkAttachment{}, networkPreparationError(machine, "create or recover isolated network namespace", network.Name, "", err)
		}
		if err := m.ensureBridge(ctx, anchor, network); err != nil {
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "prepare network bridge", network.Name, "", err)
		}
		tap := tapName(machine.ID, network.ID, index)
		if err := m.prepareTap(ctx, anchor, network, tap); err != nil {
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "attach TAP interface to bridge", network.Name, tap, err)
		}
		tapFile, openErr := m.ipClient().OpenTap(ctx, anchor, tap)
		if openErr != nil {
			_ = m.releaseTap(ctx, anchor, tap)
			m.cleanupPrepared(ctx, append(attachment.NICs, domain.NICAttachment{NetworkID: network.ID, NamespacePID: anchor, NamespaceHolderPID: holder}))
			return domain.NetworkAttachment{}, networkPreparationError(machine, "open TAP interface", network.Name, tap, openErr)
		}
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{
			NetworkID: network.ID, Bridge: network.Bridge, Tap: tap, MTU: network.MTU,
			NamespacePID: anchor, NamespaceHolderPID: holder, TapFile: tapFile,
		})
	}
	return attachment, nil
}

func networkPreparationError(machine domain.Machine, stage, network, iface string, cause error) error {
	var structured *diagnostic.Error
	if errors.As(cause, &structured) {
		return cause
	}
	fields := []diagnostic.Field{{Label: "machine", Value: machine.Name}}
	if network != "" {
		fields = append(fields, diagnostic.Field{Label: "network", Value: network})
	}
	if iface != "" {
		fields = append(fields, diagnostic.Field{Label: "interface", Value: iface})
	}
	fields = append(fields, diagnostic.Field{Label: "stage", Value: stage})
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine network preparation failed", Fields: fields, Hint: "run 'vm doctor' to inspect host networking support", Cause: cause}
}

func (m *AttachmentService) cleanupPrepared(ctx context.Context, nics []domain.NICAttachment) {
	stopped := make(map[int]string)
	for _, nic := range nics {
		if nic.TapFile != nil {
			_ = nic.TapFile.Close()
		}
		if nic.NamespacePID > 0 && nic.Tap != "" {
			_ = m.releaseTap(ctx, nic.NamespacePID, nic.Tap)
		}
		if nic.NamespaceHolderPID > 0 {
			stopped[nic.NamespaceHolderPID] = nic.NetworkID
		}
	}
	for pid, networkID := range stopped {
		_ = m.ipClient().StopNamespace(pid)
		_ = m.Store.ClearNetworkNamespacePID(context.WithoutCancel(ctx), networkID, pid)
	}
}

func (m *AttachmentService) Release(ctx context.Context, attachment domain.NetworkAttachment) error {
	if len(attachment.NICs) == 0 {
		return nil
	}
	legacyTaps := make(map[string]struct{})
	for _, nic := range attachment.NICs {
		anchor := nic.NamespacePID
		if anchor == 0 {
			anchor = attachment.NamespacePID
			legacyTaps[nic.Tap] = struct{}{}
		}
		observation := m.ipClient().ObserveNamespace(anchor, nic.NetworkID)
		if nic.NamespacePID > 0 && anchor > 0 && (!observation.Alive || !observation.Owned) {
			if err := m.Store.ClearNetworkNamespacePID(ctx, nic.NetworkID, anchor); err != nil && !errors.Is(err, identifier.ErrNotFound) {
				return err
			}
			continue
		}
		if anchor > 0 && observation.Alive && nic.Tap != "" {
			_ = m.releaseTap(ctx, anchor, nic.Tap)
		}
		if nic.NamespacePID == 0 {
			continue
		}
		retain, err := m.networkRuntimeInUse(ctx, nic.NetworkID, nic.Tap, "", "")
		if err != nil {
			return err
		}
		if !retain && anchor > 0 {
			_ = m.ipClient().StopNamespace(anchor)
			if err := m.Store.ClearNetworkNamespacePID(ctx, nic.NetworkID, anchor); err != nil && !errors.Is(err, identifier.ErrNotFound) {
				return err
			}
		}
	}
	if attachment.NamespacePID > 0 && len(legacyTaps) != 0 {
		retain, err := m.legacyNamespaceInUse(ctx, attachment.NamespacePID, legacyTaps)
		if err != nil {
			return err
		}
		if !retain {
			_ = m.ipClient().StopNamespace(attachment.NamespacePID)
		}
	}
	return nil
}

func (m *AttachmentService) legacyNamespaceInUse(ctx context.Context, namespacePID int, excludedTaps map[string]struct{}) (bool, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.NamespacePID != namespacePID {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if _, excluded := excludedTaps[nic.Tap]; !excluded {
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *AttachmentService) Destroy(ctx context.Context, network domain.Network) error {
	if network.Bridge == "" || network.NamespacePID == 0 {
		return nil
	}
	anchor := network.NamespacePID
	observation := m.ipClient().ObserveNamespace(anchor, network.ID)
	if !observation.Alive || !observation.Owned {
		return nil
	}
	if err := m.ipClient().DeleteBridge(ctx, anchor, network.Bridge); err != nil {
		if isPermissionError(err) {
			return &HostPrivilegeError{Network: network.Name, Operation: "delete managed bridge", Capability: "CAP_SYS_ADMIN", Err: syscall.EPERM}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network runtime cleanup failed", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "stage", Value: "delete bridge"}}, Hint: "inspect the network namespace before retrying", Cause: err}
	}
	_ = m.ipClient().StopNamespace(anchor)
	return nil
}

func (m *namespaceRuntime) networkNamespace(ctx context.Context, network domain.Network) (anchor, holder int, err error) {
	current, err := m.Store.ResolveNetwork(ctx, network.ID)
	if err != nil {
		return 0, 0, err
	}
	observation := m.ipClient().ObserveNamespace(current.NamespacePID, current.ID)
	if current.NamespacePID > 0 && observation.Alive && observation.Owned {
		return current.NamespacePID, 0, nil
	}
	if current.NamespacePID > 0 {
		if err := m.Store.ClearNetworkNamespacePID(ctx, current.ID, current.NamespacePID); err != nil {
			return 0, 0, err
		}
	}
	legacy, err := m.legacyNetworkConsumers(ctx, current.ID)
	if err != nil {
		return 0, 0, err
	}
	if len(legacy) != 0 {
		return 0, 0, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "network runtime requires namespace migration",
			Fields: []diagnostic.Field{{Label: "network", Value: current.Name}, {Label: "running machines", Lines: legacy}},
			Hint:   "stop the listed machines, then retry so the network can start in its isolated namespace",
		}
	}
	holder, err = m.ipClient().StartNamespace(ctx, current.ID)
	if err != nil {
		return 0, 0, namespaceStartError(err)
	}
	if err := m.Store.UpdateNetworkNamespacePID(ctx, current.ID, holder); err != nil {
		_ = m.ipClient().StopNamespace(holder)
		return 0, 0, err
	}
	return holder, holder, nil
}

func (m *namespaceRuntime) legacyNetworkConsumers(ctx context.Context, networkID string) ([]string, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	var consumers []string
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || machine.Runtime.NamespacePID < 1 || !m.ipClient().ObserveNamespace(machine.Runtime.NamespacePID, "").Alive {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if nic.NetworkID == networkID && nic.NamespacePID == 0 {
				consumers = append(consumers, machine.Name)
				break
			}
		}
	}
	sort.Strings(consumers)
	return consumers, nil
}

func (m *namespaceRuntime) networkRuntimeInUse(ctx context.Context, networkID, excludedTap, excludedPair, excludedExport string) (bool, error) {
	machines, err := m.Store.List(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		for _, nic := range machine.Runtime.NICs {
			if nic.NetworkID == networkID && nic.Tap != excludedTap {
				return true, nil
			}
		}
	}
	pairs, err := m.Store.ListNetworkPairs(ctx)
	if err != nil {
		return false, err
	}
	for _, pair := range pairs {
		if pair.ID != excludedPair && pair.LocalNetworkID == networkID && pair.NamespacePID > 0 && m.ipClient().ObserveNamespace(pair.NamespacePID, "").Alive {
			return true, nil
		}
	}
	exports, err := m.Store.ListNetworkExports(ctx)
	if err != nil {
		return false, err
	}
	for _, export := range exports {
		if export.ID != excludedExport && export.NetworkID == networkID && (export.DesiredState == domain.ExportVisible || export.OperationState == domain.ExportApplying) {
			return true, nil
		}
	}
	return false, nil
}

func (m *namespaceRuntime) networkAnchorOwned(pid int, networkID string) bool {
	return m.ipClient().ObserveNamespace(pid, networkID).Owned
}

func (m *namespaceRuntime) ensureBridge(ctx context.Context, anchor int, network domain.Network) error {
	return m.ipClient().EnsureBridge(ctx, anchor, toolip.Bridge{Name: network.Bridge, MTU: network.MTU})
}

func (m *AttachmentService) prepareTap(ctx context.Context, anchor int, network domain.Network, tap string) error {
	return m.ipClient().EnsureTap(ctx, anchor, toolip.Tap{Name: tap, Bridge: network.Bridge, MTU: network.MTU})
}

func (m *AttachmentService) releaseTap(ctx context.Context, anchor int, tap string) error {
	return m.ipClient().DeleteTap(ctx, anchor, tap)
}

func namespaceStartError(err error) error {
	var start *toolip.StartError
	if !errors.As(err, &start) {
		return err
	}
	if start.Missing {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a required networking tool is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: start.Executable}, {Label: "provided by", Value: "util-linux"}}, Hint: "install util-linux and retry", Cause: err}
	}
	if start.Policy {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "rootless network namespace could not start", Fields: []diagnostic.Field{{Label: "executable", Value: start.Executable}, {Label: "reason", Value: "blocked by host security policy"}}, Hint: "run 'just setup-dev' to authorize the repository-built vm executable", Cause: err}
	}
	code := diagnostic.CodeUnavailable
	fields := []diagnostic.Field{{Label: "executable", Value: start.Executable}}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		code = diagnostic.CodeTimeout
		fields = []diagnostic.Field{{Label: "timeout", Value: "15s"}}
	}
	return &diagnostic.Error{Code: code, Summary: "rootless network namespace could not start", Fields: fields, Hint: "run 'vm doctor' to inspect host networking support", Cause: err}
}

func (m *AttachmentService) resolve(ctx context.Context, name string) (domain.Network, error) {
	return Resolve(ctx, m.Store, name)
}

func Resolve(ctx context.Context, store *state.Store, name string) (domain.Network, error) {
	if name == "" {
		name = "default"
	}
	if name != "default" {
		return store.ResolveNetwork(ctx, name)
	}
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: interfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return store.EnsureDefaultNetwork(ctx, network)
}

func interfaceName(prefix, id string) string {
	compact := strings.ReplaceAll(id, "-", "")
	length := 15 - len(prefix)
	if len(compact) > length {
		compact = compact[:length]
	}
	return prefix + compact
}

func tapName(machineID, networkID string, index int) string {
	compact := strings.ReplaceAll(macaddr.ForID(machineID+"\x00"+networkID+"\x00"+strconv.Itoa(index)), ":", "")
	return "vmt" + compact
}

func MACForID(id string) string {
	return macaddr.ForID(id)
}

func MACForAttachment(machineID, networkID string) string {
	return macaddr.ForAttachment(machineID, networkID)
}
