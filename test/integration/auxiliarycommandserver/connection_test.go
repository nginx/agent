// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package auxiliarycommandserver

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	network2 "github.com/moby/moby/api/types/network"

	mpi "github.com/nginx/agent/v3/api/grpc/mpi/v1"
	"github.com/nginx/agent/v3/test/integration/utils"
	"github.com/stretchr/testify/suite"
)

const (
	eventuallyTimeout  = 1 * time.Second
	eventuallyInterval = 100 * time.Millisecond
)

type AuxiliaryTestSuite struct {
	suite.Suite
	teardownTest func(tb testing.TB)
	instanceID   string
}

func (s *AuxiliaryTestSuite) SetupSuite() {
	t := s.T()
	// Expect errors in logs should be false for recconnection tests
	// For now for these test we will skip checking the logs for errors
	slog.Info("starting auxiliary command server tests")
	s.teardownTest = utils.SetupConnectionTest(t, false, false, true,
		"../../config/agent/nginx-agent-with-auxiliary-command.conf")
}

func (s *AuxiliaryTestSuite) TearDownSuite() {
	slog.Info("finished auxiliary command server tests")
	s.teardownTest(s.T())
}

func TestAuxiliaryTestSuite(t *testing.T) {
	suite.Run(t, new(AuxiliaryTestSuite))
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test1_Connection() {
	slog.Info("starting auxiliary command server connection test")
	s.instanceID = utils.VerifyConnection(s.T(), 2, utils.MockManagementPlaneAPIAddress)
	s.False(s.T().Failed())
	utils.VerifyUpdateDataPlaneHealth(s.T(), utils.MockManagementPlaneAPIAddress)

	utils.VerifyConnection(s.T(), 2, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.False(s.T().Failed())
	utils.VerifyUpdateDataPlaneHealth(s.T(), utils.AuxiliaryMockManagementPlaneAPIAddress)

	commandResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.MockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, commandResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", commandResponses[0].GetCommandResponse().GetMessage())

	// Drain initial auxiliary file sync before Test2 restarts the container so it cannot retry into Test3.
	auxResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, auxResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", auxResponses[0].GetCommandResponse().GetMessage())
	slog.Info("finished auxiliary command server connection test")
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test2_Reconnection() {
	slog.Info("starting auxiliary command server reconnection test")
	ctx := context.Background()
	timeout := 15 * time.Second

	originalID := utils.VerifyConnection(s.T(), 2, utils.AuxiliaryMockManagementPlaneAPIAddress)
	stopErr := utils.AuxiliaryMockManagementPlaneGrpcContainer.Stop(context.Background(), &timeout)

	s.Require().NoError(stopErr)

	utils.VerifyConnection(s.T(), 2, utils.MockManagementPlaneAPIAddress)
	s.False(s.T().Failed())

	startErr := utils.AuxiliaryMockManagementPlaneGrpcContainer.Start(ctx)
	s.Require().NoError(startErr)

	ipAddress, err := utils.AuxiliaryMockManagementPlaneGrpcContainer.Host(ctx)
	s.Require().NoError(err)
	ports, err := utils.AuxiliaryMockManagementPlaneGrpcContainer.Ports(ctx)
	s.Require().NoError(err)

	port, err := network2.ParsePort("9096/tcp")
	s.Require().NoError(err)
	utils.AuxiliaryMockManagementPlaneAPIAddress = net.JoinHostPort(ipAddress, ports[port][0].HostPort)

	currentID := utils.VerifyConnection(s.T(), 2, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(originalID, currentID)
	slog.Info("finished auxiliary command server reconnection test")
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test3_DataplaneHealthRequest() {
	slog.Info("starting auxiliary command server data plane health request test")
	utils.ClearManagementPlaneResponses(s.T(), utils.MockManagementPlaneAPIAddress)
	utils.ClearManagementPlaneResponses(s.T(), utils.AuxiliaryMockManagementPlaneAPIAddress)

	request := `{
			"message_meta": {
				"message_id": "5d0fa83e-351c-4009-90cd-1f2acce2d184",
				"correlation_id": "79794c1c-8e91-47c1-a92c-b9a0c3f1a263",
				"timestamp": "2023-01-15T01:30:15.01Z"
			},
			"health_request": {}
		}`

	client := resty.New()
	client.SetRetryCount(utils.RetryCount).SetRetryWaitTime(utils.RetryWaitTime).
		SetRetryMaxWaitTime(utils.RetryMaxWaitTime)

	url := fmt.Sprintf("http://%s/api/v1/requests", utils.MockManagementPlaneAPIAddress)
	resp, err := client.R().EnableTrace().SetBody(request).Post(url)

	s.Require().NoError(err)
	s.Equal(http.StatusOK, resp.StatusCode())

	// Check command server has 2 ManagementPlaneResponses as it has sent the request
	commandResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.MockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, commandResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully sent health status update", commandResponses[0].GetCommandResponse().GetMessage())
	s.False(s.T().Failed())

	// Check auxiliary server still only has 1 ManagementPlaneResponses as it didn't send the request
	s.Eventually(func() bool {
		responses := utils.ManagementPlaneResponses(s.T(), 0, utils.AuxiliaryMockManagementPlaneAPIAddress)
		return len(responses) == 0
	}, eventuallyTimeout, eventuallyInterval, "Expected no responses from auxiliary server, got some")
	slog.Info("finished auxiliary command server data plane health request test")
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test4_FileWatcher() {
	slog.Info("starting auxiliary command server file watcher test")
	// Clear any previous responses from previous tests
	utils.ClearManagementPlaneResponses(s.T(), utils.MockManagementPlaneAPIAddress)
	utils.ClearManagementPlaneResponses(s.T(), utils.AuxiliaryMockManagementPlaneAPIAddress)
	ctx := context.Background()

	err := utils.Container.CopyFileToContainer(
		ctx,
		"../../config/nginx/nginx-with-server-block-access-log.conf",
		"/etc/nginx/nginx.conf",
		0o666,
	)
	s.Require().NoError(err)

	// Check command server has 2 ManagementPlaneResponses from updating a file on disk
	commandResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.MockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, commandResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", commandResponses[0].GetCommandResponse().GetMessage())

	// Check auxiliary server has 2 ManagementPlaneResponses from updating a file on disk
	auxResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, auxResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", auxResponses[0].GetCommandResponse().GetMessage())
	slog.Info("finished auxiliary command server file watcher test")
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test5_ConfigApply() {
	slog.Info("starting auxiliary command server config apply test")
	utils.ClearManagementPlaneResponses(s.T(), utils.MockManagementPlaneAPIAddress)
	utils.ClearManagementPlaneResponses(s.T(), utils.AuxiliaryMockManagementPlaneAPIAddress)

	ctx := context.Background()

	newConfigFile := "../../config/nginx/nginx-with-test-location.conf"

	if os.Getenv("IMAGE_PATH") == "/nginx-plus/agent" {
		newConfigFile = "../../config/nginx/nginx-plus-with-test-location.conf"
	}

	err := utils.MockManagementPlaneGrpcContainer.CopyFileToContainer(
		ctx,
		newConfigFile,
		fmt.Sprintf("/mock-management-plane-grpc/config/%s/etc/nginx/nginx.conf", s.instanceID),
		0o666,
	)

	s.Require().NoError(err)

	utils.PerformConfigApply(s.T(), s.instanceID, utils.MockManagementPlaneAPIAddress)

	commandResponses := utils.ManagementPlaneResponses(s.T(), 2, utils.MockManagementPlaneAPIAddress)

	sort.Slice(commandResponses, func(i, j int) bool {
		return commandResponses[i].GetCommandResponse().GetMessage() <
			commandResponses[j].GetCommandResponse().GetMessage()
	})

	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, commandResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Config apply successful", commandResponses[0].GetCommandResponse().GetMessage())
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, commandResponses[1].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", commandResponses[1].GetCommandResponse().GetMessage())

	auxResponses := utils.ManagementPlaneResponses(s.T(), 1, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_OK, auxResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Successfully updated all files", auxResponses[0].GetCommandResponse().GetMessage())

	// Check the config version is the same in both command and auxiliary servers
	commandOverview := utils.CurrentFileOverview(s.T(), s.instanceID, utils.MockManagementPlaneAPIAddress)
	auxOverview := utils.CurrentFileOverview(s.T(), s.instanceID, utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(commandOverview.GetConfigVersion(), auxOverview.GetConfigVersion())
	slog.Info("finished auxiliary command server config apply test")
}

func (s *AuxiliaryTestSuite) TestAuxiliary_Test6_ConfigApplyInvalid() {
	slog.Info("starting auxiliary command server invalid config apply test")
	utils.ClearManagementPlaneResponses(s.T(), utils.MockManagementPlaneAPIAddress)
	utils.ClearManagementPlaneResponses(s.T(), utils.AuxiliaryMockManagementPlaneAPIAddress)

	utils.PerformConfigApply(s.T(), s.instanceID, utils.AuxiliaryMockManagementPlaneAPIAddress)

	commandResponses := utils.ManagementPlaneResponses(s.T(), 1,
		utils.AuxiliaryMockManagementPlaneAPIAddress)
	s.Equal(mpi.CommandResponse_COMMAND_STATUS_FAILURE,
		commandResponses[0].GetCommandResponse().GetStatus())
	s.Equal("Config apply failed", commandResponses[0].GetCommandResponse().GetMessage())
	s.Equal("Unable to process request. Management plane is configured as read only.",
		commandResponses[0].GetCommandResponse().GetError())
	slog.Info("finished auxiliary command server invalid config apply test")
}
