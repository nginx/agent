// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package command

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/cenkalti/backoff/v7"

	mpi "github.com/nginx/agent/v3/api/grpc/mpi/v1"
	"github.com/nginx/agent/v3/internal/config"
	"github.com/nginx/agent/v3/internal/grpc"
	"github.com/nginx/agent/v3/internal/logger"
	"github.com/nginx/agent/v3/pkg/id"

	"google.golang.org/protobuf/types/known/timestamppb"

	backoffHelpers "github.com/nginx/agent/v3/internal/backoff"
)

var _ commandService = (*CommandService)(nil)

const createConnectionMaxElapsedTime = 0

type (
	CommandService struct {
		commandServiceClient       mpi.CommandServiceClient
		subscription               *commandSubscription
		agentConfig                *config.Config
		isConnected                *atomic.Bool
		connectionResetInProgress  *atomic.Bool
		subscribeChannel           chan *mpi.ManagementPlaneRequest
		resource                   *mpi.Resource
		subscribeClientMutex       sync.Mutex
		resourceMutex              sync.Mutex
		agentConfigMutex           sync.RWMutex
		createConnectinoInProgress sync.Mutex
	}

	// Each subscribe stream owns its apply queue. The management plane sends
	// the current config again when it opens a new stream.
	commandSubscription struct {
		client           mpi.CommandService_SubscribeClient
		cancel           context.CancelFunc
		done             <-chan struct{}
		configApplyQueue map[string][]*mpi.ManagementPlaneRequest // instance ID, guarded by subscribeClientMutex
		sendMutex        sync.Mutex
	}
)

func NewCommandService(
	commandServiceClient mpi.CommandServiceClient,
	agentConfig *config.Config,
	subscribeChannel chan *mpi.ManagementPlaneRequest,
) *CommandService {
	return &CommandService{
		commandServiceClient:      commandServiceClient,
		agentConfig:               agentConfig,
		isConnected:               &atomic.Bool{},
		connectionResetInProgress: &atomic.Bool{},
		subscribeChannel:          subscribeChannel,
		resource:                  &mpi.Resource{},
	}
}

func (cs *CommandService) IsConnected() bool {
	return cs.isConnected.Load()
}

func (cs *CommandService) UpdateDataPlaneStatus(
	ctx context.Context,
	resource *mpi.Resource,
) error {
	correlationID := logger.CorrelationID(ctx)
	if !cs.isConnected.Load() {
		return errors.New("command service client not connected yet")
	}

	request := &mpi.UpdateDataPlaneStatusRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     id.GenerateMessageID(),
			CorrelationId: correlationID,
			Timestamp:     timestamppb.Now(),
		},
		Resource: resource,
	}

	cfg := cs.config()
	backOffCtx, backoffCancel := context.WithTimeout(ctx, cfg.Client.Backoff.MaxElapsedTime)
	defer backoffCancel()

	sendDataPlaneStatus := func() (*mpi.UpdateDataPlaneStatusResponse, error) {
		slog.DebugContext(ctx, "Sending data plane status update request", "request", request,
			"parent_correlation_id", correlationID)

		cs.subscribeClientMutex.Lock()
		if cs.commandServiceClient == nil {
			cs.subscribeClientMutex.Unlock()
			return nil, errors.New("command service client is not initialized")
		}

		grpcCtx, cancel := context.WithTimeout(ctx, cfg.Client.Grpc.ResponseTimeout)
		defer cancel()

		response, updateError := cs.commandServiceClient.UpdateDataPlaneStatus(grpcCtx, request)
		cs.subscribeClientMutex.Unlock()

		validatedError := grpc.ValidateGrpcError(updateError)
		if validatedError != nil {
			slog.ErrorContext(grpcCtx, "Failed to send update data plane status", "error", validatedError)

			return nil, validatedError
		}

		return response, nil
	}

	response, err := backoff.Retry(
		backOffCtx,
		sendDataPlaneStatus,
		backoffHelpers.RetryOptions(backOffCtx, cfg.Client.Backoff)...,
	)
	if err != nil {
		return err
	}
	slog.DebugContext(ctx, "UpdateDataPlaneStatus response", "response", response)

	cs.resourceMutex.Lock()
	defer cs.resourceMutex.Unlock()
	cs.resource = resource

	return err
}

func (cs *CommandService) UpdateDataPlaneHealth(ctx context.Context, instanceHealths []*mpi.InstanceHealth) error {
	if !cs.isConnected.Load() {
		return errors.New("command service client not connected yet")
	}

	correlationID := logger.CorrelationID(ctx)

	request := &mpi.UpdateDataPlaneHealthRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     id.GenerateMessageID(),
			CorrelationId: correlationID,
			Timestamp:     timestamppb.Now(),
		},
		InstanceHealths: instanceHealths,
	}

	cfg := cs.config()
	backOffCtx, backoffCancel := context.WithTimeout(ctx, cfg.Client.Backoff.MaxElapsedTime)
	defer backoffCancel()

	response, err := backoff.Retry(
		backOffCtx,
		cs.dataPlaneHealthCallback(ctx, request),
		backoffHelpers.RetryOptions(backOffCtx, cfg.Client.Backoff)...,
	)
	if err != nil {
		return err
	}

	slog.DebugContext(ctx, "UpdateDataPlaneHealth response", "response", response)

	return err
}

func (cs *CommandService) SendDataPlaneResponse(ctx context.Context, response *mpi.DataPlaneResponse) error {
	slog.DebugContext(ctx, "Sending data plane response", "response", response)
	cfg := cs.config()
	backOffCtx, backoffCancel := context.WithTimeout(ctx, cfg.Client.Backoff.MaxElapsedTime)
	defer backoffCancel()

	subscription, err := cs.handleConfigApplyResponse(ctx, response)
	if err != nil {
		return err
	}

	return backoffHelpers.WaitUntil(
		backOffCtx,
		cfg.Client.Backoff,
		cs.sendDataPlaneResponseCallback(ctx, subscription, response),
	)
}

func (cs *CommandService) Reconfigure(ctx context.Context, agentConfig *config.Config) error {
	cs.agentConfigMutex.Lock()
	defer cs.agentConfigMutex.Unlock()

	slog.DebugContext(ctx, "Command plugin is reconfiguring to update agent configuration", "config", agentConfig)
	cs.agentConfig = agentConfig

	return nil
}

// Subscribe to the Management Plane for incoming commands.
func (cs *CommandService) Subscribe(ctx context.Context) {
	cfg := cs.config()
	commonSettings := &config.BackOff{
		InitialInterval:     cfg.Client.Backoff.InitialInterval,
		MaxInterval:         cfg.Client.Backoff.MaxInterval,
		MaxElapsedTime:      createConnectionMaxElapsedTime,
		RandomizationFactor: cfg.Client.Backoff.RandomizationFactor,
		Multiplier:          cfg.Client.Backoff.Multiplier,
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
			retryError := backoffHelpers.WaitUntil(ctx, commonSettings, cs.receiveCallback(ctx))
			if retryError != nil {
				slog.WarnContext(ctx, "Failed to receive messages from subscribe stream", "error", retryError)
			}
		}
	}
}

func (cs *CommandService) CreateConnection(
	ctx context.Context,
	resource *mpi.Resource,
) (resp *mpi.CreateConnectionResponse, err error) {
	cs.resourceMutex.Lock()
	cs.resource = resource
	cs.resourceMutex.Unlock()

	return cs.createConnectionCall(ctx)
}

func (cs *CommandService) UpdateClient(ctx context.Context, client mpi.CommandServiceClient) error {
	cs.connectionResetInProgress.Store(true)
	defer cs.connectionResetInProgress.Store(false)

	cs.subscribeClientMutex.Lock()
	if cs.subscription != nil {
		cs.subscription.cancel()
		cs.subscription = nil
	}
	cs.commandServiceClient = client
	cs.isConnected.Store(false)
	cs.subscribeClientMutex.Unlock()

	_, err := cs.createConnectionCall(ctx)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "Finished updating command service client and re-establishing connection")

	return nil
}

func (cs *CommandService) createConnectionCall(ctx context.Context) (*mpi.CreateConnectionResponse, error) {
	cs.createConnectinoInProgress.Lock()
	defer cs.createConnectinoInProgress.Unlock()
	cs.resourceMutex.Lock()
	defer cs.resourceMutex.Unlock()

	correlationID := logger.CorrelationID(ctx)
	if len(cs.resource.GetInstances()) <= 1 {
		slog.InfoContext(ctx, "No Data Plane Instance found")
	}

	if cs.isConnected.Load() {
		return nil, errors.New("command service already connected")
	}

	request := &mpi.CreateConnectionRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     id.GenerateMessageID(),
			CorrelationId: correlationID,
			Timestamp:     timestamppb.Now(),
		},
		Resource: cs.resource,
	}

	cfg := cs.config()
	commonSettings := &config.BackOff{
		InitialInterval:     cfg.Client.Backoff.InitialInterval,
		MaxInterval:         cfg.Client.Backoff.MaxInterval,
		MaxElapsedTime:      createConnectionMaxElapsedTime,
		RandomizationFactor: cfg.Client.Backoff.RandomizationFactor,
		Multiplier:          cfg.Client.Backoff.Multiplier,
	}

	slog.DebugContext(ctx, "Sending create connection request", "request", request)
	resp, err := backoff.Retry(
		ctx,
		cs.connectCallback(ctx, request),
		backoffHelpers.RetryOptions(ctx, commonSettings)...,
	)
	if err != nil {
		cs.isConnected.Store(false)
		return nil, err
	}

	slog.InfoContext(ctx, "Connection created", "response", resp)
	slog.InfoContext(ctx, "Agent connected")

	cs.isConnected.Store(true)

	return resp, nil
}

// Retry callback for sending a data plane response to the Management Plane.
func (cs *CommandService) sendDataPlaneResponseCallback(
	ctx context.Context,
	subscription *commandSubscription,
	response *mpi.DataPlaneResponse,
) func() error {
	return func() error {
		cs.subscribeClientMutex.Lock()
		current := cs.subscription
		cs.subscribeClientMutex.Unlock()

		if subscription != nil && subscription != current {
			return backoff.Permanent(errors.New("subscribe stream closed before the response was sent"))
		}
		if current == nil {
			return errors.New("subscribe client is not initialized")
		}

		current.sendMutex.Lock()
		defer current.sendMutex.Unlock()

		err := current.client.Send(response)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to send data plane response", "error", err)

			return err
		}

		return nil
	}
}

func (cs *CommandService) handleConfigApplyResponse(
	ctx context.Context,
	response *mpi.DataPlaneResponse,
) (*commandSubscription, error) {
	cs.subscribeClientMutex.Lock()
	subscription := cs.subscription
	instanceID := response.GetInstanceId()
	correlationID := response.GetMessageMeta().GetCorrelationId()
	var queue []*mpi.ManagementPlaneRequest
	if subscription != nil {
		queue = subscription.configApplyQueue[instanceID]
	}
	indexOfConfigApplyRequest := -1

	for index, configApplyRequest := range queue {
		if configApplyRequest.GetMessageMeta().GetCorrelationId() == correlationID {
			indexOfConfigApplyRequest = index

			break
		}
	}

	if indexOfConfigApplyRequest < 0 {
		cs.subscribeClientMutex.Unlock()

		if response.GetRequestType() == mpi.DataPlaneResponse_CONFIG_APPLY_REQUEST {
			slog.WarnContext(ctx, "No queued config apply request matches the response",
				"instance_id", instanceID, "correlation_id", correlationID)
		}

		return subscription, nil
	}

	requestsToRespond := queue[:indexOfConfigApplyRequest]
	queue[indexOfConfigApplyRequest] = nil
	pending := queue[indexOfConfigApplyRequest+1:]
	var nextRequest *mpi.ManagementPlaneRequest
	if len(pending) == 0 {
		delete(subscription.configApplyQueue, instanceID)
	} else {
		subscription.configApplyQueue[instanceID] = pending
		nextRequest = pending[0]
	}
	cs.subscribeClientMutex.Unlock()

	err := cs.sendEarlierConfigApplyResponses(ctx, subscription, response, requestsToRespond)
	if nextRequest != nil {
		cs.dispatchRequest(subscription, nextRequest)
	}

	return subscription, err
}

func (cs *CommandService) sendEarlierConfigApplyResponses(
	ctx context.Context,
	subscription *commandSubscription,
	response *mpi.DataPlaneResponse,
	requests []*mpi.ManagementPlaneRequest,
) error {
	cfg := cs.config()
	for _, req := range requests {
		newResponse := &mpi.DataPlaneResponse{
			MessageMeta: &mpi.MessageMeta{
				MessageId:     id.GenerateMessageID(),
				CorrelationId: req.GetMessageMeta().GetCorrelationId(),
				Timestamp:     timestamppb.Now(),
			},
			CommandResponse: response.GetCommandResponse(),
			InstanceId:      response.GetInstanceId(),
			RequestType:     response.GetRequestType(),
		}

		slog.DebugContext(ctx, "Sending data plane response for queued config apply request", "response", newResponse)
		backOffCtx, backoffCancel := context.WithTimeout(ctx, cfg.Client.Backoff.MaxElapsedTime)

		err := backoffHelpers.WaitUntil(
			backOffCtx,
			cfg.Client.Backoff,
			cs.sendDataPlaneResponseCallback(ctx, subscription, newResponse),
		)
		backoffCancel()

		if err != nil {
			slog.ErrorContext(ctx, "Failed to send data plane response", "error", err)

			return err
		}
	}

	return nil
}

// Retry callback for sending a data plane health status to the Management Plane.
func (cs *CommandService) dataPlaneHealthCallback(
	ctx context.Context,
	request *mpi.UpdateDataPlaneHealthRequest,
) func() (*mpi.UpdateDataPlaneHealthResponse, error) {
	cfg := cs.config()
	return func() (*mpi.UpdateDataPlaneHealthResponse, error) {
		slog.DebugContext(ctx, "Sending data plane health update request", "request", request)

		cs.subscribeClientMutex.Lock()
		if cs.commandServiceClient == nil {
			cs.subscribeClientMutex.Unlock()
			return nil, errors.New("command service client is not initialized")
		}

		grpcCtx, cancel := context.WithTimeout(ctx, cfg.Client.Grpc.ResponseTimeout)
		defer cancel()

		response, updateError := cs.commandServiceClient.UpdateDataPlaneHealth(grpcCtx, request)
		cs.subscribeClientMutex.Unlock()

		validatedError := grpc.ValidateGrpcError(updateError)

		if validatedError != nil {
			slog.ErrorContext(grpcCtx, "Failed to send update data plane health", "error", validatedError)

			return nil, validatedError
		}

		return response, nil
	}
}

// Retry callback for receiving messages from the Management Plane subscription.
func (cs *CommandService) receiveCallback(ctx context.Context) func() error {
	return func() error {
		cs.subscribeClientMutex.Lock()
		if cs.connectionResetInProgress.Load() {
			cs.subscribeClientMutex.Unlock()
			slog.DebugContext(ctx, "Connection reset in progress, skipping receive from subscribe stream")

			return nil
		}

		if subscription := cs.subscription; subscription != nil {
			cs.subscribeClientMutex.Unlock()

			return cs.receiveRequest(ctx, subscription)
		}

		if cs.commandServiceClient == nil {
			cs.subscribeClientMutex.Unlock()

			return errors.New("command service client is not initialized")
		}

		streamCtx, cancel := context.WithCancel(ctx)
		client, err := cs.commandServiceClient.Subscribe(streamCtx)
		if err != nil {
			cancel()
			cs.subscribeClientMutex.Unlock()

			return cs.handleSubscribeError(ctx, err, "create subscribe client")
		}

		if client == nil {
			cancel()
			cs.subscribeClientMutex.Unlock()

			return errors.New("subscribe service client not initialized yet")
		}

		subscription := &commandSubscription{
			client:           client,
			cancel:           cancel,
			done:             streamCtx.Done(),
			configApplyQueue: make(map[string][]*mpi.ManagementPlaneRequest),
		}
		cs.subscription = subscription
		cs.subscribeClientMutex.Unlock()

		return cs.receiveRequest(ctx, subscription)
	}
}

func (cs *CommandService) receiveRequest(ctx context.Context, subscription *commandSubscription) error {
	request, recvError := subscription.client.Recv()
	if recvError != nil {
		cs.subscribeClientMutex.Lock()
		current := cs.subscription == subscription
		if current {
			subscription.cancel()
			cs.subscription = nil
		}
		cs.subscribeClientMutex.Unlock()

		if current && ctx.Err() == nil {
			return cs.handleSubscribeError(ctx, recvError, "receive message from subscribe stream")
		}

		return recvError
	}

	if cs.isValidRequest(ctx, request) {
		switch request.GetRequest().(type) {
		case *mpi.ManagementPlaneRequest_ConfigApplyRequest:
			cs.queueConfigApplyRequest(ctx, subscription, request)
		default:
			cs.dispatchRequest(subscription, request)
		}
	}

	return nil
}

func (cs *CommandService) handleSubscribeError(ctx context.Context, err error, errorMsg string) error {
	cs.isConnected.Store(false)

	slog.ErrorContext(ctx, fmt.Sprintf("Failed to %s. "+
		"Trying create connection rpc again", errorMsg), "error", err)

	_, connectionErr := cs.createConnectionCall(ctx)
	if connectionErr != nil {
		slog.ErrorContext(ctx, "Unable to create connection", "error", connectionErr)
	}

	return err
}

func (cs *CommandService) queueConfigApplyRequest(
	ctx context.Context, subscription *commandSubscription, request *mpi.ManagementPlaneRequest,
) {
	cs.subscribeClientMutex.Lock()
	if cs.subscription != subscription {
		cs.subscribeClientMutex.Unlock()

		return
	}

	instanceID := request.GetConfigApplyRequest().GetOverview().GetConfigVersion().GetInstanceId()
	subscription.configApplyQueue[instanceID] = append(subscription.configApplyQueue[instanceID], request)
	firstRequest := len(subscription.configApplyQueue[instanceID]) == 1
	cs.subscribeClientMutex.Unlock()

	if firstRequest {
		cs.dispatchRequest(subscription, request)
	} else {
		slog.DebugContext(
			ctx,
			"Config apply request is already in progress, queuing new config apply request",
			"request", request,
		)
	}
}

func (cs *CommandService) dispatchRequest(subscription *commandSubscription, request *mpi.ManagementPlaneRequest) {
	select {
	case <-subscription.done:
		return
	default:
	}

	select {
	case <-subscription.done:
	case cs.subscribeChannel <- request:
	}
}

func (cs *CommandService) isValidRequest(ctx context.Context, request *mpi.ManagementPlaneRequest) bool {
	var validRequest bool

	switch request.GetRequest().(type) {
	case *mpi.ManagementPlaneRequest_ConfigApplyRequest:
		requestInstanceID := request.GetConfigApplyRequest().GetOverview().GetConfigVersion().GetInstanceId()
		validRequest = cs.checkIfInstanceExists(ctx, request, requestInstanceID)
	case *mpi.ManagementPlaneRequest_ConfigUploadRequest:
		requestInstanceID := request.GetConfigUploadRequest().GetOverview().GetConfigVersion().GetInstanceId()
		validRequest = cs.checkIfInstanceExists(ctx, request, requestInstanceID)
	case *mpi.ManagementPlaneRequest_ActionRequest:
		requestInstanceID := request.GetActionRequest().GetInstanceId()
		validRequest = cs.checkIfInstanceExists(ctx, request, requestInstanceID)
	case *mpi.ManagementPlaneRequest_ContentUpdateRequest:
		requestInstanceID := request.GetContentUpdateRequest().GetOverview().GetConfigVersion().GetInstanceId()
		validRequest = cs.checkIfInstanceExists(ctx, request, requestInstanceID)
	default:
		validRequest = true
	}

	return validRequest
}

func (cs *CommandService) checkIfInstanceExists(
	ctx context.Context,
	request *mpi.ManagementPlaneRequest,
	requestInstanceID string,
) bool {
	instanceFound := false

	cs.resourceMutex.Lock()
	for _, instance := range cs.resource.GetInstances() {
		if instance.GetInstanceMeta().GetInstanceId() == requestInstanceID {
			instanceFound = true
		}
	}
	cs.resourceMutex.Unlock()

	if !instanceFound {
		slog.WarnContext(
			ctx,
			"Unable to handle request, instance not found",
			"instance", requestInstanceID,
			"request", request,
		)

		response := &mpi.DataPlaneResponse{
			MessageMeta: &mpi.MessageMeta{
				MessageId:     id.GenerateMessageID(),
				CorrelationId: request.GetMessageMeta().GetCorrelationId(),
				Timestamp:     timestamppb.Now(),
			},
			CommandResponse: &mpi.CommandResponse{
				Status:  mpi.CommandResponse_COMMAND_STATUS_FAILURE,
				Message: "Unable to handle request",
				Error:   "Instance ID not found",
			},
			InstanceId: requestInstanceID,
		}
		err := cs.SendDataPlaneResponse(ctx, response)
		if err != nil {
			slog.ErrorContext(ctx, "Failed to send data plane response", "error", err)
		}
	}

	return instanceFound
}

// Retry callback for establishing the connection between the Management Plane and the Agent.
func (cs *CommandService) connectCallback(
	ctx context.Context,
	request *mpi.CreateConnectionRequest,
) func() (*mpi.CreateConnectionResponse, error) {
	cfg := cs.config()
	return func() (*mpi.CreateConnectionResponse, error) {
		grpcCtx, cancel := context.WithTimeout(ctx, cfg.Client.Grpc.ResponseTimeout)
		defer cancel()

		cs.subscribeClientMutex.Lock()
		response, connectErr := cs.commandServiceClient.CreateConnection(grpcCtx, request)
		cs.subscribeClientMutex.Unlock()

		validatedError := grpc.ValidateGrpcError(connectErr)
		if validatedError != nil {
			slog.ErrorContext(grpcCtx, "Failed to create connection", "error", validatedError)

			return nil, validatedError
		}

		return response, nil
	}
}

func (cs *CommandService) config() *config.Config {
	cs.agentConfigMutex.RLock()
	defer cs.agentConfigMutex.RUnlock()

	return cs.agentConfig
}
