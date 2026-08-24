// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
)

const (
	networkCreateTimeout  = 15 * time.Second
	networkDestroyTimeout = 2 * time.Minute
	networkExportTimeout  = 30 * time.Second
)

type CreateNetwork func(context.Context, CreateNetworkRequest) (NetworkResponse, error)
type ListNetworks func(context.Context, ListNetworksRequest) (ListNetworksResponse, error)
type InspectNetwork func(context.Context, NetworkTargetRequest) (NetworkObservationResponse, error)
type DestroyNetwork func(context.Context, NetworkTargetRequest) (NetworkResponse, error)
type ExportNetwork func(context.Context, NetworkTargetRequest) (NetworkExportResponse, error)
type UnexportNetwork func(context.Context, NetworkTargetRequest) (NetworkExportResponse, error)
type ReconcileNetworks func(context.Context, ReconcileNetworksRequest) (ListNetworksResponse, error)

type CreateResolvedNetwork func(context.Context, network.CreationRequest) (domain.Network, error)
type DestroyResolvedNetwork func(context.Context, network.DestructionRequest) (domain.Network, error)
type ResolveNetworkTarget func(context.Context, string) (domain.Network, error)
type ListObservedNetworks func(context.Context) ([]network.Observation, error)
type InspectObservedNetwork func(context.Context, string) (network.Observation, error)
type ReconcileObservedNetworks func(context.Context) ([]network.Observation, error)
type ExportResolvedNetwork func(context.Context, domain.Network) (network.ExportResult, error)

type NetworkService struct {
	Create    CreateNetwork
	List      ListNetworks
	Inspect   InspectNetwork
	Destroy   DestroyNetwork
	Export    ExportNetwork
	Unexport  UnexportNetwork
	Reconcile ReconcileNetworks
}

type NetworkServiceConfig struct {
	CreateResolved    CreateResolvedNetwork
	DestroyResolved   DestroyResolvedNetwork
	Resolve           ResolveNetworkTarget
	ListObserved      ListObservedNetworks
	InspectObserved   InspectObservedNetwork
	ReconcileObserved ReconcileObservedNetworks
	ExportResolved    ExportResolvedNetwork
	UnexportResolved  ExportResolvedNetwork
}

type CreateNetworkRequest struct {
	Name string
	MTU  int
}

type ListNetworksRequest struct{}
type ReconcileNetworksRequest struct{}

type NetworkTargetRequest struct {
	Target string
}

type NetworkObservation struct {
	Network domain.Network
	Export  *domain.NetworkExport
	Runtime domain.ExportRuntimeState
}

type NetworkResponse struct {
	Network domain.Network
}

type ListNetworksResponse struct {
	Observations []NetworkObservation
}

type NetworkObservationResponse struct {
	Observation NetworkObservation
}

type NetworkExportResponse struct {
	Network  domain.Network
	Export   domain.NetworkExport
	Observed domain.ExportRuntimeState
}

func NewNetworkService(config NetworkServiceConfig) NetworkService {
	service := networkApplication{config: config}
	return NetworkService{
		Create: service.create, List: service.list, Inspect: service.inspect,
		Destroy: service.destroy, Export: service.export, Unexport: service.unexport,
		Reconcile: service.reconcile,
	}
}

type networkApplication struct {
	config NetworkServiceConfig
}

func (s networkApplication) create(ctx context.Context, request CreateNetworkRequest) (NetworkResponse, error) {
	if s.config.CreateResolved == nil {
		return NetworkResponse{}, unavailableNetworkOperation("create")
	}
	opCtx, cancel := context.WithTimeout(ctx, networkCreateTimeout)
	defer cancel()
	created, err := s.config.CreateResolved(opCtx, network.CreationRequest{Name: request.Name, MTU: request.MTU})
	return NetworkResponse{Network: created}, err
}

func (s networkApplication) list(ctx context.Context, _ ListNetworksRequest) (ListNetworksResponse, error) {
	if s.config.ListObserved == nil {
		return ListNetworksResponse{}, unavailableNetworkOperation("list")
	}
	observations, err := s.config.ListObserved(ctx)
	return ListNetworksResponse{Observations: networkObservations(observations)}, err
}

func (s networkApplication) inspect(ctx context.Context, request NetworkTargetRequest) (NetworkObservationResponse, error) {
	if s.config.InspectObserved == nil {
		return NetworkObservationResponse{}, unavailableNetworkOperation("inspect")
	}
	observation, err := s.config.InspectObserved(ctx, request.Target)
	return NetworkObservationResponse{Observation: networkObservation(observation)}, err
}

func (s networkApplication) destroy(ctx context.Context, request NetworkTargetRequest) (NetworkResponse, error) {
	if s.config.DestroyResolved == nil {
		return NetworkResponse{}, unavailableNetworkOperation("destroy")
	}
	opCtx, cancel := context.WithTimeout(ctx, networkDestroyTimeout)
	defer cancel()
	destroyed, err := s.config.DestroyResolved(opCtx, network.DestructionRequest{Target: request.Target})
	return NetworkResponse{Network: destroyed}, err
}

func (s networkApplication) export(ctx context.Context, request NetworkTargetRequest) (NetworkExportResponse, error) {
	return s.changeExport(ctx, request.Target, "export", s.config.ExportResolved)
}

func (s networkApplication) unexport(ctx context.Context, request NetworkTargetRequest) (NetworkExportResponse, error) {
	return s.changeExport(ctx, request.Target, "unexport", s.config.UnexportResolved)
}

func (s networkApplication) changeExport(ctx context.Context, target, operation string, change ExportResolvedNetwork) (NetworkExportResponse, error) {
	if s.config.Resolve == nil || change == nil {
		return NetworkExportResponse{}, unavailableNetworkOperation(operation)
	}
	resolved, err := s.config.Resolve(ctx, target)
	if err != nil {
		return NetworkExportResponse{}, err
	}
	opCtx, cancel := context.WithTimeout(ctx, networkExportTimeout)
	defer cancel()
	result, err := change(opCtx, resolved)
	if err != nil {
		return NetworkExportResponse{Network: resolved}, err
	}
	return NetworkExportResponse{Network: result.Network, Export: result.Export, Observed: result.Observed}, err
}

func (s networkApplication) reconcile(ctx context.Context, _ ReconcileNetworksRequest) (ListNetworksResponse, error) {
	if s.config.ReconcileObserved == nil {
		return ListNetworksResponse{}, unavailableNetworkOperation("reconcile")
	}
	observations, err := s.config.ReconcileObserved(ctx)
	return ListNetworksResponse{Observations: networkObservations(observations)}, err
}

func networkObservations(values []network.Observation) []NetworkObservation {
	result := make([]NetworkObservation, 0, len(values))
	for _, value := range values {
		result = append(result, networkObservation(value))
	}
	return result
}

func networkObservation(value network.Observation) NetworkObservation {
	return NetworkObservation{Network: value.Network, Export: value.Export, Runtime: value.Runtime}
}

func unavailableNetworkOperation(operation string) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network operation is unavailable", Fields: []diagnostic.Field{{Label: "operation", Value: operation}}}
}
