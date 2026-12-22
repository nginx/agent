// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package command

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/nginx/agent/v3/internal/logger"
	"github.com/nginx/agent/v3/test/helpers"
	"github.com/nginx/agent/v3/test/stub"

	"github.com/nginx/agent/v3/api/grpc/mpi/v1/v1fakes"
	"github.com/nginx/agent/v3/test/protos"
	"github.com/nginx/agent/v3/test/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	mpi "github.com/nginx/agent/v3/api/grpc/mpi/v1"
)

type FakeSubscribeClient struct {
	grpc.ClientStream
}

func (*FakeSubscribeClient) Send(*mpi.DataPlaneResponse) error {
	return nil
}

//nolint:nilnil // required nil return
func (*FakeSubscribeClient) Recv() (*mpi.ManagementPlaneRequest, error) {
	time.Sleep(1 * time.Second)

	return nil, nil
}

type FakeConfigApplySubscribeClient struct {
	grpc.ClientStream
}

func (*FakeConfigApplySubscribeClient) Send(*mpi.DataPlaneResponse) error {
	return nil
}

func (*FakeConfigApplySubscribeClient) Recv() (*mpi.ManagementPlaneRequest, error) {
	nginxInstance := protos.NginxOssInstance([]string{})

	return &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     "1",
			CorrelationId: "123",
			Timestamp:     timestamppb.Now(),
		},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: &mpi.ConfigApplyRequest{
				Overview: &mpi.FileOverview{
					ConfigVersion: &mpi.ConfigVersion{
						InstanceId: nginxInstance.GetInstanceMeta().GetInstanceId(),
						Version:    "4215432",
					},
				},
			},
		},
	}, nil
}

func TestCommandService_receiveCallback_configApplyRequest(t *testing.T) {
	fakeSubscribeClient := &FakeConfigApplySubscribeClient{}
	ctx := context.Background()
	subscribeCtx, subscribeCancel := context.WithCancel(ctx)

	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	commandServiceClient.SubscribeReturns(fakeSubscribeClient, nil)

	subscribeChannel := make(chan *mpi.ManagementPlaneRequest)

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		subscribeChannel,
	)
	go commandService.Subscribe(subscribeCtx)
	defer subscribeCancel()

	nginxInstance := protos.NginxOssInstance([]string{})
	commandService.resourceMutex.Lock()
	commandService.resource.Instances = append(commandService.resource.Instances, nginxInstance)
	commandService.resourceMutex.Unlock()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		requestFromChannel := <-subscribeChannel
		assert.NotNil(t, requestFromChannel)
		wg.Done()
	}()

	assert.Eventually(
		t,
		func() bool { return commandServiceClient.SubscribeCallCount() > 0 },
		2*time.Second,
		10*time.Millisecond,
	)

	wg.Wait()

	commandService.subscribeClientMutex.Lock()
	defer commandService.subscribeClientMutex.Unlock()
	require.NotNil(t, commandService.subscription)
	assert.Len(t, commandService.subscription.configApplyQueue, 1)
}

func TestCommandService_UpdateDataPlaneStatus(t *testing.T) {
	ctx := context.Background()

	fakeSubscribeClient := &FakeSubscribeClient{}

	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	commandServiceClient.SubscribeReturns(fakeSubscribeClient, nil)

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)
	// Fail first time since there are no other instances besides the agent
	err := commandService.UpdateDataPlaneStatus(ctx, protos.HostResource())
	require.Error(t, err)

	resource := protos.HostResource()
	resource.Instances = append(resource.Instances, protos.NginxOssInstance([]string{}))
	_, connectionErr := commandService.CreateConnection(ctx, resource)
	require.NoError(t, connectionErr)
	err = commandService.UpdateDataPlaneStatus(ctx, resource)

	require.NoError(t, err)
	assert.Equal(t, 1, commandServiceClient.UpdateDataPlaneStatusCallCount())
}

func TestCommandService_UpdateDataPlaneStatusSubscribeError(t *testing.T) {
	correlationID, _ := helpers.CreateTestIDs(t)
	ctx := context.WithValue(
		context.Background(),
		logger.CorrelationIDContextKey,
		slog.Any(logger.CorrelationIDKey, correlationID.String()),
	)

	fakeSubscribeClient := &FakeSubscribeClient{}

	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	commandServiceClient.SubscribeReturns(fakeSubscribeClient, errors.New("sub error"))
	commandServiceClient.UpdateDataPlaneStatusReturns(nil, errors.New("ret error"))

	logBuf := &bytes.Buffer{}
	stub.StubLoggerWith(logBuf)

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)

	commandService.isConnected.Store(true)

	err := commandService.UpdateDataPlaneStatus(ctx, protos.HostResource())
	require.Error(t, err)

	helpers.ValidateLog(t, "Failed to send update data plane status", logBuf)

	logBuf.Reset()
}

func TestCommandService_CreateConnection(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)

	// connection created when no nginx instance found
	resource := protos.HostResource()
	_, err := commandService.CreateConnection(ctx, resource)
	require.NoError(t, err)
}

func TestCommandService_UpdateClient(t *testing.T) {
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	ctx := context.Background()

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)
	err := commandService.UpdateClient(ctx, commandServiceClient)
	require.NoError(t, err)
	assert.NotNil(t, commandService.commandServiceClient)
}

type configApplyStream struct {
	grpc.ClientStream
	requests  []*mpi.ManagementPlaneRequest
	responses []*mpi.DataPlaneResponse
}

func (s *configApplyStream) Recv() (*mpi.ManagementPlaneRequest, error) {
	if len(s.requests) == 0 {
		return nil, io.EOF
	}

	request := s.requests[0]
	s.requests = s.requests[1:]

	return request, nil
}

func (s *configApplyStream) Send(response *mpi.DataPlaneResponse) error {
	s.responses = append(s.responses, response)

	return nil
}

func newConfigApplyRequest(instanceID, correlationID string) *mpi.ManagementPlaneRequest {
	return &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{CorrelationId: correlationID},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: protos.CreateConfigApplyRequest(&mpi.FileOverview{
				ConfigVersion: &mpi.ConfigVersion{InstanceId: instanceID},
			}),
		},
	}
}

func TestCommandService_ConfigApplyQueuesPerInstance(t *testing.T) {
	ctx := t.Context()
	instanceA := protos.NginxOssInstance(nil)
	instanceB := protos.NginxPlusInstance(nil)
	idA := instanceA.GetInstanceMeta().GetInstanceId()
	idB := instanceB.GetInstanceMeta().GetInstanceId()
	firstA := newConfigApplyRequest(idA, "first A")
	pendingA := newConfigApplyRequest(idA, "pending A")
	firstB := newConfigApplyRequest(idB, "first B")

	client := &v1fakes.FakeCommandServiceClient{}
	client.SubscribeReturns(&configApplyStream{
		requests: []*mpi.ManagementPlaneRequest{firstA, pendingA, firstB},
	}, nil)
	dispatches := make(chan *mpi.ManagementPlaneRequest, 3)
	service := NewCommandService(client, types.AgentConfig(), dispatches)
	_, err := service.CreateConnection(ctx, &mpi.Resource{Instances: []*mpi.Instance{instanceA, instanceB}})
	require.NoError(t, err)

	receive := service.receiveCallback(ctx)
	require.NoError(t, receive())
	require.Len(t, dispatches, 1)
	require.Same(t, firstA, <-dispatches)

	require.NoError(t, receive())
	require.Empty(t, dispatches)

	require.NoError(t, receive())
	require.Len(t, dispatches, 1)
	require.Same(t, firstB, <-dispatches)
}

func TestCommandService_ConfigApplyAfterReconnect(t *testing.T) {
	testCases := []struct {
		name          string
		replaceClient bool
	}{
		{name: "Test 1: stream closed"},
		{name: "Test 2: client replaced", replaceClient: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := t.Context()
			instance := protos.NginxOssInstance(nil)
			instanceID := instance.GetInstanceMeta().GetInstanceId()

			oldRequest := newConfigApplyRequest(instanceID, "old in flight")
			oldPending := newConfigApplyRequest(instanceID, "old pending")
			initialSync := newConfigApplyRequest(instanceID, "initial sync")
			nextRequest := newConfigApplyRequest(instanceID, "next config")
			oldStream := &configApplyStream{requests: []*mpi.ManagementPlaneRequest{oldRequest, oldPending}}
			newStream := &configApplyStream{requests: []*mpi.ManagementPlaneRequest{initialSync, nextRequest}}
			client := &v1fakes.FakeCommandServiceClient{}
			client.SubscribeReturns(oldStream, nil)
			dispatches := make(chan *mpi.ManagementPlaneRequest, 4)
			service := NewCommandService(client, types.AgentConfig(), dispatches)
			_, err := service.CreateConnection(ctx, &mpi.Resource{Instances: []*mpi.Instance{instance}})
			require.NoError(t, err)

			receive := service.receiveCallback(ctx)
			require.NoError(t, receive())
			require.NoError(t, receive())
			require.Len(t, dispatches, 1)
			require.Same(t, oldRequest, <-dispatches)

			if testCase.replaceClient {
				newClient := &v1fakes.FakeCommandServiceClient{}
				newClient.SubscribeReturns(newStream, nil)
				require.NoError(t, service.UpdateClient(ctx, newClient))
			} else {
				require.ErrorIs(t, receive(), io.EOF)
				client.SubscribeReturns(newStream, nil)
			}

			require.NoError(t, receive())
			require.NoError(t, receive())
			require.Len(t, dispatches, 1, "the new stream must dispatch its initial config immediately")
			require.Same(t, initialSync, <-dispatches)

			responseFor := func(request *mpi.ManagementPlaneRequest) *mpi.DataPlaneResponse {
				return &mpi.DataPlaneResponse{
					MessageMeta: request.GetMessageMeta(),
					InstanceId:  instanceID,
					RequestType: mpi.DataPlaneResponse_CONFIG_APPLY_REQUEST,
				}
			}

			previousLogger := slog.Default()
			t.Cleanup(func() { slog.SetDefault(previousLogger) })
			logBuf := &bytes.Buffer{}
			stub.StubLoggerWith(logBuf)

			lateResponse := responseFor(oldRequest)
			require.NoError(t, service.SendDataPlaneResponse(ctx, lateResponse))
			require.Len(t, newStream.responses, 1)
			require.Same(t, lateResponse, newStream.responses[0])
			helpers.ValidateLog(t, `level=WARN msg="No queued config apply request matches the response"`, logBuf)
			helpers.ValidateLog(t, "instance_id="+instanceID, logBuf)
			helpers.ValidateLog(t, `correlation_id="old in flight"`, logBuf)
			require.Empty(t, dispatches, "a late response must not advance the new stream's queue")
			require.NoError(t, service.SendDataPlaneResponse(ctx, responseFor(initialSync)))
			require.Len(t, dispatches, 1)
			require.Same(t, nextRequest, <-dispatches)

			response := responseFor(nextRequest)
			require.NoError(t, service.SendDataPlaneResponse(ctx, response))
			require.NotEmpty(t, newStream.responses)
			assert.Same(t, response, newStream.responses[len(newStream.responses)-1])
		})
	}
}

func TestCommandService_ConfigApplyDispatchCanceledOnReset(t *testing.T) {
	ctx := t.Context()
	stream := &FakeConfigApplySubscribeClient{}
	client := &v1fakes.FakeCommandServiceClient{}
	client.SubscribeReturns(stream, nil)
	service := NewCommandService(client, types.AgentConfig(), make(chan *mpi.ManagementPlaneRequest))
	instance := protos.NginxOssInstance(nil)
	_, err := service.CreateConnection(ctx, &mpi.Resource{Instances: []*mpi.Instance{instance}})
	require.NoError(t, err)

	received := make(chan error, 1)
	go func() {
		received <- service.receiveCallback(ctx)()
	}()

	instanceID := instance.GetInstanceMeta().GetInstanceId()
	require.Eventually(t, func() bool {
		service.subscribeClientMutex.Lock()
		defer service.subscribeClientMutex.Unlock()

		return service.subscription != nil && len(service.subscription.configApplyQueue[instanceID]) == 1
	}, 2*time.Second, 10*time.Millisecond)

	require.NoError(t, service.UpdateClient(ctx, &v1fakes.FakeCommandServiceClient{}))
	select {
	case err = <-received:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("old subscription is still waiting to dispatch its config apply")
	}
}

func TestCommandService_UpdateDataPlaneHealth(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)

	// connection not created yet
	err := commandService.UpdateDataPlaneHealth(ctx, protos.InstanceHealths())

	require.Error(t, err)
	assert.Equal(t, 0, commandServiceClient.UpdateDataPlaneHealthCallCount())

	// connection created
	resource := protos.HostResource()
	resource.Instances = append(resource.Instances, protos.NginxOssInstance([]string{}))
	_, err = commandService.CreateConnection(ctx, resource)
	require.NoError(t, err)
	assert.Equal(t, 1, commandServiceClient.CreateConnectionCallCount())

	err = commandService.UpdateDataPlaneHealth(ctx, protos.InstanceHealths())

	require.NoError(t, err)
	assert.Equal(t, 1, commandServiceClient.UpdateDataPlaneHealthCallCount())
}

func TestCommandService_SendDataPlaneResponse(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	subscribeClient := &FakeSubscribeClient{}

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)

	commandService.subscribeClientMutex.Lock()
	commandService.subscription = &commandSubscription{client: subscribeClient}
	commandService.subscribeClientMutex.Unlock()

	err := commandService.SendDataPlaneResponse(ctx, protos.OKDataPlaneResponse())

	require.NoError(t, err)
}

func TestCommandService_SendDataPlaneResponse_configApplyRequest(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	subscribeClient := &FakeSubscribeClient{}
	subscribeChannel := make(chan *mpi.ManagementPlaneRequest)

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		subscribeChannel,
	)

	request1 := &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     "1",
			CorrelationId: "123",
			Timestamp:     timestamppb.Now(),
		},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: &mpi.ConfigApplyRequest{
				Overview: &mpi.FileOverview{
					Files: []*mpi.File{},
					ConfigVersion: &mpi.ConfigVersion{
						InstanceId: "12314",
						Version:    "4215432",
					},
				},
			},
		},
	}

	request2 := &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     "2",
			CorrelationId: "1232",
			Timestamp:     timestamppb.Now(),
		},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: &mpi.ConfigApplyRequest{
				Overview: &mpi.FileOverview{
					Files: []*mpi.File{},
					ConfigVersion: &mpi.ConfigVersion{
						InstanceId: "12314",
						Version:    "4215432",
					},
				},
			},
		},
	}

	request3 := &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     "3",
			CorrelationId: "1233",
			Timestamp:     timestamppb.Now(),
		},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: &mpi.ConfigApplyRequest{
				Overview: &mpi.FileOverview{
					Files: []*mpi.File{},
					ConfigVersion: &mpi.ConfigVersion{
						InstanceId: "12314",
						Version:    "4215432",
					},
				},
			},
		},
	}

	request4 := &mpi.ManagementPlaneRequest{
		MessageMeta: &mpi.MessageMeta{
			MessageId:     "4",
			CorrelationId: "1234",
			Timestamp:     timestamppb.Now(),
		},
		Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
			ConfigApplyRequest: &mpi.ConfigApplyRequest{
				Overview: &mpi.FileOverview{
					Files: []*mpi.File{},
					ConfigVersion: &mpi.ConfigVersion{
						InstanceId: "12314",
						Version:    "4215432",
					},
				},
			},
		},
	}

	commandService.subscribeClientMutex.Lock()
	commandService.subscription = &commandSubscription{
		client: subscribeClient,
		configApplyQueue: map[string][]*mpi.ManagementPlaneRequest{
			"12314": {request1, request2, request3, request4},
		},
	}
	commandService.subscribeClientMutex.Unlock()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		requestFromChannel := <-subscribeChannel
		assert.Equal(t, request3, requestFromChannel)
		wg.Done()
	}()

	err := commandService.SendDataPlaneResponse(
		ctx,
		&mpi.DataPlaneResponse{
			MessageMeta: &mpi.MessageMeta{
				MessageId:     uuid.NewString(),
				CorrelationId: "1232",
				Timestamp:     timestamppb.Now(),
			},
			CommandResponse: &mpi.CommandResponse{
				Status:  mpi.CommandResponse_COMMAND_STATUS_OK,
				Message: "Success",
			},
			InstanceId: "12314",
		},
	)

	require.NoError(t, err)

	commandService.subscribeClientMutex.Lock()
	defer commandService.subscribeClientMutex.Unlock()
	assert.Len(t, commandService.subscription.configApplyQueue["12314"], 2)
	assert.Equal(t, request3, commandService.subscription.configApplyQueue["12314"][0])
	wg.Wait()
}

func TestCommandService_isValidRequest(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}
	subscribeClient := &FakeSubscribeClient{}

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)

	commandService.subscribeClientMutex.Lock()
	commandService.subscription = &commandSubscription{client: subscribeClient}
	commandService.subscribeClientMutex.Unlock()

	nginxInstance := protos.NginxOssInstance([]string{})

	commandService.resourceMutex.Lock()
	commandService.resource.Instances = append(commandService.resource.Instances, nginxInstance)
	commandService.resourceMutex.Unlock()

	testCases := []struct {
		req    *mpi.ManagementPlaneRequest
		name   string
		result bool
	}{
		{
			name: "Test 1: valid health request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request:     &mpi.ManagementPlaneRequest_HealthRequest{HealthRequest: &mpi.HealthRequest{}},
			},
			result: true,
		},
		{
			name: "Test 2: valid config apply request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
					ConfigApplyRequest: protos.CreateConfigApplyRequest(&mpi.FileOverview{
						Files: make([]*mpi.File, 0),
						ConfigVersion: &mpi.ConfigVersion{
							InstanceId: nginxInstance.GetInstanceMeta().GetInstanceId(),
							Version:    "e23brbei3u2bru93",
						},
					}),
				},
			},
			result: true,
		},
		{
			name: "Test 3: invalid config apply request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ConfigApplyRequest{
					ConfigApplyRequest: protos.CreateConfigApplyRequest(&mpi.FileOverview{
						Files: make([]*mpi.File, 0),
						ConfigVersion: &mpi.ConfigVersion{
							InstanceId: "unknown-id",
							Version:    "e23brbei3u2bru93",
						},
					}),
				},
			},
			result: false,
		},
		{
			name: "Test 4: valid config upload request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ConfigUploadRequest{
					ConfigUploadRequest: &mpi.ConfigUploadRequest{
						Overview: &mpi.FileOverview{
							Files: make([]*mpi.File, 0),
							ConfigVersion: &mpi.ConfigVersion{
								InstanceId: nginxInstance.GetInstanceMeta().GetInstanceId(),
								Version:    "e23brbei3u2bru93",
							},
						},
					},
				},
			},
			result: true,
		},
		{
			name: "Test 5: invalid config upload request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ConfigUploadRequest{
					ConfigUploadRequest: &mpi.ConfigUploadRequest{
						Overview: &mpi.FileOverview{
							Files: make([]*mpi.File, 0),
							ConfigVersion: &mpi.ConfigVersion{
								InstanceId: "unknown-id",
								Version:    "e23brbei3u2bru93",
							},
						},
					},
				},
			},
			result: false,
		},
		{
			name: "Test 6: valid action request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ActionRequest{
					ActionRequest: &mpi.APIActionRequest{
						InstanceId: nginxInstance.GetInstanceMeta().GetInstanceId(),
						Action:     nil,
					},
				},
			},
			result: true,
		},
		{
			name: "Test 7: invalid action request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ActionRequest{
					ActionRequest: &mpi.APIActionRequest{
						InstanceId: "unknown-id",
						Action:     nil,
					},
				},
			},
			result: false,
		},
		{
			name: "Test 8: valid content update request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ContentUpdateRequest{
					ContentUpdateRequest: &mpi.ContentUpdateRequest{
						Overview: &mpi.FileOverview{
							Files: make([]*mpi.File, 0),
							ConfigVersion: &mpi.ConfigVersion{
								InstanceId: nginxInstance.GetInstanceMeta().GetInstanceId(),
								Version:    "e23brbei3u2bru93",
							},
						},
					},
				},
			},
			result: true,
		},
		{
			name: "Test 9: invalid content update request",
			req: &mpi.ManagementPlaneRequest{
				MessageMeta: protos.CreateMessageMeta(),
				Request: &mpi.ManagementPlaneRequest_ContentUpdateRequest{
					ContentUpdateRequest: &mpi.ContentUpdateRequest{
						Overview: &mpi.FileOverview{
							Files: make([]*mpi.File, 0),
							ConfigVersion: &mpi.ConfigVersion{
								InstanceId: "unknown-id",
								Version:    "e23brbei3u2bru93",
							},
						},
					},
				},
			},
			result: false,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			result := commandService.isValidRequest(ctx, testCase.req)
			assert.Equal(t, testCase.result, result)
		})
	}
}

func TestCommandService_handleSubscribeError(t *testing.T) {
	ctx := context.Background()
	commandServiceClient := &v1fakes.FakeCommandServiceClient{}

	commandService := NewCommandService(
		commandServiceClient,
		types.AgentConfig(),
		make(chan *mpi.ManagementPlaneRequest),
	)
	require.Error(t,
		commandService.handleSubscribeError(ctx,
			errors.New("an error occurred when attempting to subscribe"),
			"Testing handleSubscribeError"))
}
