package network

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/mutation"
)

var ErrInvalidExportPlan = errors.New("invalid network export plan")

type ExportStore interface {
	NetworkExport(context.Context, string) (domain.NetworkExport, error)
	AddNetworkExport(context.Context, domain.NetworkExport) error
	UpdateNetworkExport(context.Context, domain.NetworkExport) error
	RemoveNetworkExport(context.Context, string) error
}

type ExportService struct {
	Store   ExportStore
	Runtime ExportManager
	NewID   func() (string, error)
	Now     func() time.Time
}

func NewExportService(store ExportStore, runtime ExportManager) ExportService {
	return ExportService{Store: store, Runtime: runtime, NewID: identifier.New, Now: time.Now}
}

type ExportOperation = mutation.Operation

const (
	OperationExport   ExportOperation = "export"
	OperationUnexport ExportOperation = "unexport"
)

type ExportStep = mutation.Step

const (
	StepRecordExportApplying ExportStep = "record-export-applying"
	StepPublishExport        ExportStep = "publish-network-export"
	StepHideExport           ExportStep = "hide-network-export"
	StepRecordExportReady    ExportStep = "record-export-ready"
	StepObserveExport        ExportStep = "observe-network-export"
)

type ExportReconciliationPolicy = mutation.ReconciliationPolicy

const ReconciliationObserveExport ExportReconciliationPolicy = "observe-network-export"

type ExportCompensation struct {
	FailureStep ExportStep
	Steps       []ExportStep
}

type ExportPlan struct {
	valid          bool
	operation      ExportOperation
	network        domain.Network
	export         domain.NetworkExport
	previous       domain.NetworkExport
	create         bool
	steps          []ExportStep
	compensations  []ExportCompensation
	reconciliation ExportReconciliationPolicy
}

func (p ExportPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceNetwork, ID: p.network.ID}
}

func (p ExportPlan) Operation() ExportOperation { return p.operation }
func (p ExportPlan) Network() domain.Network    { return p.network }
func (p ExportPlan) Export() domain.NetworkExport {
	return p.export
}
func (p ExportPlan) CreatesIdentity() bool { return p.create }
func (p ExportPlan) Steps() []ExportStep   { return append([]ExportStep(nil), p.steps...) }
func (p ExportPlan) Compensations() []ExportCompensation {
	result := make([]ExportCompensation, len(p.compensations))
	for i, compensation := range p.compensations {
		result[i] = compensation
		result[i].Steps = append([]ExportStep(nil), compensation.Steps...)
	}
	return result
}
func (p ExportPlan) Reconciliation() ExportReconciliationPolicy { return p.reconciliation }

type ExportResult struct {
	Network  domain.Network
	Export   domain.NetworkExport
	Observed domain.ExportRuntimeState
}

func (s ExportService) PlanExport(ctx context.Context, network domain.Network) (ExportPlan, error) {
	if err := s.validate(network); err != nil {
		return ExportPlan{}, err
	}
	export, err := s.Store.NetworkExport(ctx, network.ID)
	create := false
	if errors.Is(err, identifier.ErrNotFound) {
		newID := s.NewID
		if newID == nil {
			newID = identifier.New
		}
		id, idErr := newID()
		if idErr != nil {
			return ExportPlan{}, idErr
		}
		export = NewExport(network, id, s.now())
		create = true
	} else if err != nil {
		return ExportPlan{}, err
	}
	plan := ExportPlan{
		valid: true, operation: OperationExport, network: network, export: export,
		previous: export, create: create,
		steps:          []ExportStep{StepRecordExportApplying, StepPublishExport, StepRecordExportReady, StepObserveExport},
		compensations:  []ExportCompensation{{FailureStep: StepPublishExport, Steps: []ExportStep{StepRecordExportReady}}},
		reconciliation: ReconciliationObserveExport,
	}
	return plan, nil
}

func (s ExportService) PlanUnexport(ctx context.Context, network domain.Network) (ExportPlan, error) {
	if err := s.validate(network); err != nil {
		return ExportPlan{}, err
	}
	export, err := s.Store.NetworkExport(ctx, network.ID)
	if errors.Is(err, identifier.ErrNotFound) {
		return ExportPlan{}, &diagnostic.Error{
			Code: diagnostic.CodeNotFound, Summary: "network has not been exported",
			Fields: []diagnostic.Field{{Label: "network", Value: network.Name}},
			Hint:   fmt.Sprintf("run 'vm network export %s' to export it", network.Name), Cause: err,
		}
	}
	if err != nil {
		return ExportPlan{}, err
	}
	return ExportPlan{
		valid: true, operation: OperationUnexport, network: network, export: export, previous: export,
		steps:          []ExportStep{StepRecordExportApplying, StepHideExport, StepRecordExportReady},
		compensations:  []ExportCompensation{{FailureStep: StepHideExport, Steps: []ExportStep{StepRecordExportReady}}},
		reconciliation: ReconciliationObserveExport,
	}, nil
}

func (s ExportService) Apply(ctx context.Context, plan ExportPlan) (ExportResult, error) {
	if err := s.validatePlan(plan); err != nil {
		return ExportResult{}, err
	}
	current, err := s.Store.NetworkExport(ctx, plan.network.ID)
	if plan.create {
		if err == nil || !errors.Is(err, identifier.ErrNotFound) {
			if err != nil {
				return ExportResult{}, err
			}
			return ExportResult{}, staleExportPlan(plan.network, "network export identity changed")
		}
	} else {
		if err != nil {
			return ExportResult{}, err
		}
		if current != plan.previous {
			return ExportResult{}, staleExportPlan(plan.network, "saved network export changed")
		}
	}

	export := plan.export
	export.OperationState = domain.ExportApplying
	export.UpdatedAt = s.now()
	if plan.create {
		if err := s.Store.AddNetworkExport(ctx, export); err != nil {
			return ExportResult{}, err
		}
	} else if err := s.Store.UpdateNetworkExport(ctx, export); err != nil {
		return ExportResult{}, err
	}

	var runtimeErr error
	switch plan.operation {
	case OperationExport:
		runtimeErr = s.Runtime.Publish(ctx, plan.network, export)
	case OperationUnexport:
		runtimeErr = s.Runtime.Hide(ctx, plan.network, export)
	}
	if runtimeErr != nil {
		if rollbackErr := s.restore(context.WithoutCancel(ctx), plan); rollbackErr != nil {
			return ExportResult{}, exportCompensationError(plan, runtimeErr, rollbackErr)
		}
		return ExportResult{}, runtimeErr
	}

	if plan.operation == OperationExport {
		export.DesiredState = domain.ExportVisible
	} else {
		export.DesiredState = domain.ExportHidden
	}
	export.OperationState = domain.ExportReady
	export.UpdatedAt = s.now()
	if err := s.Store.UpdateNetworkExport(ctx, export); err != nil {
		return ExportResult{}, exportStateDisagreement(plan, err)
	}
	result := ExportResult{Network: plan.network, Export: export}
	if plan.operation == OperationUnexport {
		return result, nil
	}
	observed, err := s.Runtime.Observe(ctx, plan.network, export)
	if err != nil {
		return result, &diagnostic.Error{
			Code:    diagnostic.CodeUnavailable,
			Summary: "network was exported but its runtime could not be inspected",
			Fields:  []diagnostic.Field{{Label: "network", Value: plan.network.Name}, {Label: "saved state", Value: "exported"}},
			Hint:    fmt.Sprintf("run 'vm network inspect %s' to inspect it", plan.network.Name), Cause: err,
		}
	}
	result.Observed = observed
	return result, nil
}

func (s ExportService) validate(network domain.Network) error {
	if s.Store == nil {
		return invalidExportPlan("network export store is unavailable")
	}
	if s.Runtime == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network exports are not supported by this VM backend"}
	}
	if network.ID == "" || network.Name == "" {
		return invalidExportPlan("network identity is incomplete")
	}
	return nil
}

func (s ExportService) validatePlan(plan ExportPlan) error {
	if err := s.validate(plan.network); err != nil {
		return err
	}
	if !plan.valid || (plan.operation != OperationExport && plan.operation != OperationUnexport) {
		return invalidExportPlan("network export plan is uninitialized")
	}
	if plan.export.ID == "" || plan.export.NetworkID != plan.network.ID {
		return invalidExportPlan("network export target does not match its network")
	}
	if plan.create && plan.operation != OperationExport {
		return invalidExportPlan("unexport plan cannot create an export identity")
	}
	return nil
}

func (s ExportService) restore(ctx context.Context, plan ExportPlan) error {
	if plan.create {
		return s.Store.RemoveNetworkExport(ctx, plan.export.ID)
	}
	previous := plan.previous
	previous.OperationState = domain.ExportReady
	previous.UpdatedAt = s.now()
	return s.Store.UpdateNetworkExport(ctx, previous)
}

func (s ExportService) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

func invalidExportPlan(reason string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "network export plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: reason}},
		Hint:   "create a new network export plan before applying it", Cause: ErrInvalidExportPlan,
	}
}

func staleExportPlan(network domain.Network, reason string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "network export changed after planning",
		Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "change", Value: reason}},
		Hint:   "inspect the network and retry the operation", Cause: ErrInvalidExportPlan,
	}
}

func exportCompensationError(plan ExportPlan, cause, rollback error) error {
	return &diagnostic.Error{
		Code:    diagnostic.CodeInternal,
		Summary: "network export operation failed and its saved state could not be restored",
		Fields:  []diagnostic.Field{{Label: "network", Value: plan.network.Name}, {Label: "operation", Value: string(plan.operation)}},
		Hint:    fmt.Sprintf("run 'vm network inspect %s' before retrying", plan.network.Name),
		Cause:   cause, Related: []error{rollback},
	}
}

func exportStateDisagreement(plan ExportPlan, cause error) error {
	observed, saved := "exported", "hidden"
	if plan.operation == OperationUnexport {
		observed, saved = "hidden", "exported"
	}
	return &diagnostic.Error{
		Code:    diagnostic.CodeInternal,
		Summary: "network export changed but its saved state could not be updated",
		Fields:  []diagnostic.Field{{Label: "network", Value: plan.network.Name}, {Label: "observed runtime state", Value: observed}, {Label: "saved state", Value: saved}},
		Hint:    fmt.Sprintf("run 'vm network inspect %s' before retrying", plan.network.Name), Cause: cause,
	}
}
