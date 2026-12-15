// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package helpers

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcLog "github.com/testcontainers/testcontainers-go/log"
	"github.com/testcontainers/testcontainers-go/wait"
)

// logContainer collects and prints all logs from a container to the test output.
func logContainer(ctx context.Context, tb testing.TB, name string, container testcontainers.Container) {
	tb.Helper()

	tb.Logf("======================== Logging %s Container Logs ========================", name)
	logReader, err := container.Logs(ctx)
	require.NoError(tb, err)
	defer logReader.Close()

	buf, err := io.ReadAll(logReader)
	require.NoError(tb, err)
	tb.Log(string(buf))
}

// startContainerFromDockerfile builds and starts a container, emitting Docker build logs only on failure.
func startContainerFromDockerfile(
	ctx context.Context,
	tb testing.TB,
	req testcontainers.ContainerRequest,
) testcontainers.Container {
	tb.Helper()

	var buildLog bytes.Buffer
	req.FromDockerfile.BuildLogWriter = &buildLog

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
		Logger:           tcLog.TestLogger(tb),
	})
	testcontainers.CleanupContainer(tb, container)
	if err != nil && buildLog.Len() > 0 {
		tb.Log("======================== Logging Docker Build Logs ========================")
		tb.Log(buildLog.String())
	}
	require.NoError(tb, err)

	return container
}

// logInstalledVersions logs the nginx and agent versions in the container; test/report lists them in the step summary.
func logInstalledVersions(ctx context.Context, tb testing.TB, container testcontainers.Container) {
	tb.Helper()

	nginx := strings.TrimPrefix(execOutput(ctx, container, "nginx", "-v"), "nginx version: ")
	agent := strings.TrimPrefix(execOutput(ctx, container, "nginx-agent", "--version"), "nginx-agent version ")
	tb.Logf("Installed versions: %s, nginx-agent %s", nginx, agent)
}

// execOutput returns the trimmed combined output of cmd, or "unknown" if it fails; it never fails the test.
func execOutput(ctx context.Context, container testcontainers.Container, cmd ...string) string {
	exitCode, out, err := container.Exec(ctx, cmd, tcexec.Multiplexed())
	if err != nil || exitCode != 0 {
		return "unknown"
	}
	buf, err := io.ReadAll(out)
	if err != nil {
		return "unknown"
	}

	return strings.TrimSpace(string(buf))
}

func matchingLogLines(logs, substr string) []string {
	var matches []string
	for line := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(line, substr) {
			matches = append(matches, line)
		}
	}

	return matches
}

func assertLogNotContains(tb testing.TB, logs, substr, msg string) {
	tb.Helper()

	assert.Empty(tb, matchingLogLines(logs, substr), msg)
}

const (
	configFilePermissions = 0o600
	dockerContextPath     = "../../../"

	packageNameKey            = "PACKAGE_NAME"
	packagesRepoKey           = "PACKAGES_REPO"
	baseImageKey              = "BASE_IMAGE"
	osReleaseKey              = "OS_RELEASE"
	osVersionKey              = "OS_VERSION"
	entryPointKey             = "ENTRY_POINT"
	containerNginxImageRegKey = "CONTAINER_NGINX_IMAGE_REGISTRY"
	imagePathKey              = "IMAGE_PATH"
	tagKey                    = "TAG"
)

const (
	extractFileMaxAttempts = 10
	extractFileRetryDelay  = 200 * time.Millisecond
)

type Parameters struct {
	NginxConfigPath          string
	NginxAgentConfigPath     string
	NginxAgentOTELConfigPath string
	LogMessage               string
}

type ConfigFileDescriptor struct {
	ContainerPath string
	ExpectedPath  string
	LogLabel      string
}
type MockCollectorContainers struct {
	Agent      testcontainers.Container
	Otel       testcontainers.Container
	Prometheus testcontainers.Container
}

func StartContainer(
	ctx context.Context,
	tb testing.TB,
	containerNetwork *testcontainers.DockerNetwork,
	parameters *Parameters,
) testcontainers.Container {
	tb.Helper()

	packageName := Env(tb, packageNameKey)
	packageRepo := Env(tb, packagesRepoKey)
	baseImage := Env(tb, baseImageKey)
	osRelease := Env(tb, osReleaseKey)
	osVersion := Env(tb, osVersionKey)
	buildTarget := Env(tb, "BUILD_TARGET")
	dockerfilePath := Env(tb, "DOCKERFILE_PATH")
	containerRegistry := Env(tb, containerNginxImageRegKey)
	tag := Env(tb, tagKey)
	imagePath := Env(tb, imagePathKey)

	var env map[string]string
	if os.Getenv("NGINX_LICENSE_JWT") != "" {
		nginxLicenseJwt := os.Getenv("NGINX_LICENSE_JWT")
		env = map[string]string{
			"NGINX_LICENSE_JWT": nginxLicenseJwt,
		}
	}
	files := []testcontainers.ContainerFile{
		{
			HostFilePath:      parameters.NginxAgentConfigPath,
			ContainerFilePath: "/etc/nginx-agent/nginx-agent.conf",
			FileMode:          configFilePermissions,
		},
		{
			HostFilePath:      parameters.NginxConfigPath,
			ContainerFilePath: "/etc/nginx/nginx.conf",
			FileMode:          configFilePermissions,
		},
		{
			HostFilePath:      "../../config/nginx/mime.types",
			ContainerFilePath: "/etc/nginx/mime.types",
			FileMode:          configFilePermissions,
		},
	}
	if parameters.NginxAgentOTELConfigPath != "" {
		files = append(files, testcontainers.ContainerFile{
			HostFilePath:      parameters.NginxAgentOTELConfigPath,
			ContainerFilePath: "/etc/nginx-agent/my_config.yaml",
			FileMode:          configFilePermissions,
		})
	}
	buildArgs := map[string]*string{
		packageNameKey:            ToPtr(packageName),
		packagesRepoKey:           ToPtr(packageRepo),
		baseImageKey:              ToPtr(baseImage),
		osReleaseKey:              ToPtr(osRelease),
		osVersionKey:              ToPtr(osVersion),
		entryPointKey:             ToPtr("./test/docker/entrypoint.sh"),
		containerNginxImageRegKey: ToPtr(containerRegistry),
		imagePathKey:              ToPtr(imagePath),
		tagKey:                    ToPtr(tag),
	}
	maps.Copy(buildArgs, f5BuildArgs())

	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: dockerfilePath,
			KeepImage:  false,
			BuildArgs:  buildArgs,
			BuildOptionsModifier: func(buildOptions *client.ImageBuildOptions) {
				buildOptions.Target = buildTarget
			},
		},
		ExposedPorts: []string{"9091/tcp"},
		WaitingFor:   wait.ForLog(parameters.LogMessage),
		Networks: []string{
			containerNetwork.Name,
		},
		NetworkAliases: map[string][]string{
			containerNetwork.Name: {
				"agent",
			},
		},
		Files: files,
		Env:   env,
	}

	container := startContainerFromDockerfile(ctx, tb, req)
	logInstalledVersions(ctx, tb, container)

	return container
}

func StartAgentlessContainer(
	ctx context.Context,
	tb testing.TB,
	parameters *Parameters,
) testcontainers.Container {
	tb.Helper()

	packageName := Env(tb, packageNameKey)
	packageRepo := Env(tb, packagesRepoKey)
	baseImage := Env(tb, baseImageKey)
	osRelease := Env(tb, osReleaseKey)
	osVersion := Env(tb, osVersionKey)
	dockerfilePath := Env(tb, "DOCKERFILE_PATH")
	containerRegistry := Env(tb, containerNginxImageRegKey)
	tag := Env(tb, tagKey)
	imagePath := Env(tb, imagePathKey)

	buildArgs := map[string]*string{
		packageNameKey:            ToPtr(packageName),
		packagesRepoKey:           ToPtr(packageRepo),
		baseImageKey:              ToPtr(baseImage),
		osReleaseKey:              ToPtr(osRelease),
		osVersionKey:              ToPtr(osVersion),
		entryPointKey:             ToPtr("./test/docker/agentless-entrypoint.sh"),
		containerNginxImageRegKey: ToPtr(containerRegistry),
		imagePathKey:              ToPtr(imagePath),
		tagKey:                    ToPtr(tag),
	}
	maps.Copy(buildArgs, f5BuildArgs())

	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: dockerfilePath,
			KeepImage:  false,
			BuildArgs:  buildArgs,
			BuildOptionsModifier: func(buildOptions *client.ImageBuildOptions) {
				buildOptions.Target = "install-nginx"
			},
		},
		ExposedPorts: []string{"9091/tcp"},
		WaitingFor:   wait.ForLog(parameters.LogMessage),
		Files: []testcontainers.ContainerFile{
			{
				HostFilePath:      parameters.NginxConfigPath,
				ContainerFilePath: "/etc/nginx/nginx.conf",
				FileMode:          configFilePermissions,
			},
		},
	}

	return startContainerFromDockerfile(ctx, tb, req)
}

func StartNginxLessContainer(
	ctx context.Context,
	tb testing.TB,
	containerNetwork *testcontainers.DockerNetwork,
	parameters *Parameters,
) testcontainers.Container {
	tb.Helper()

	packageName := Env(tb, packageNameKey)
	packageRepo := Env(tb, packagesRepoKey)
	baseImage := Env(tb, baseImageKey)
	buildTarget := Env(tb, "BUILD_TARGET")
	osRelease := Env(tb, osReleaseKey)
	osVersion := Env(tb, osVersionKey)
	dockerfilePath := Env(tb, "DOCKERFILE_PATH")
	tag := Env(tb, tagKey)
	imagePath := Env(tb, imagePathKey)
	containerRegistry := Env(tb, containerNginxImageRegKey)

	buildArgs := map[string]*string{
		packageNameKey:            ToPtr(packageName),
		packagesRepoKey:           ToPtr(packageRepo),
		baseImageKey:              ToPtr(baseImage),
		osReleaseKey:              ToPtr(osRelease),
		osVersionKey:              ToPtr(osVersion),
		entryPointKey:             ToPtr("./test/docker/nginxless-entrypoint.sh"),
		containerNginxImageRegKey: ToPtr(containerRegistry),
		imagePathKey:              ToPtr(imagePath),
		tagKey:                    ToPtr(tag),
	}
	maps.Copy(buildArgs, f5BuildArgs())

	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: dockerfilePath,
			KeepImage:  false,
			BuildArgs:  buildArgs,
			BuildOptionsModifier: func(buildOptions *client.ImageBuildOptions) {
				buildOptions.Target = buildTarget
			},
		},
		ExposedPorts: []string{"9094/tcp"},
		WaitingFor:   wait.ForLog(parameters.LogMessage),
		Networks: []string{
			containerNetwork.Name,
		},
		NetworkAliases: map[string][]string{
			containerNetwork.Name: {
				"agent",
			},
		},
		Files: []testcontainers.ContainerFile{
			{
				HostFilePath:      parameters.NginxAgentConfigPath,
				ContainerFilePath: "/etc/nginx-agent/nginx-agent.conf",
				FileMode:          configFilePermissions,
			},
		},
	}

	return startContainerFromDockerfile(ctx, tb, req)
}

func StartMockManagementPlaneGrpcContainer(
	ctx context.Context,
	tb testing.TB,
	containerNetwork *testcontainers.DockerNetwork,
) testcontainers.Container {
	tb.Helper()

	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: "./test/mock/grpc/Dockerfile",
			KeepImage:  false,
			BuildArgs:  f5BuildArgs(),
		},
		ExposedPorts: []string{"9092/tcp", "9093/tcp"},
		Networks: []string{
			containerNetwork.Name,
		},
		NetworkAliases: map[string][]string{
			containerNetwork.Name: {
				"managementPlane",
			},
		},
		WaitingFor: wait.ForAll(
			wait.ForLog("Starting mock management plane gRPC server"),
			wait.ForMappedPort("9092/tcp"),
		),
	}

	return startContainerFromDockerfile(ctx, tb, req)
}

func StartAuxiliaryMockManagementPlaneGrpcContainer(ctx context.Context, tb testing.TB,
	containerNetwork *testcontainers.DockerNetwork,
) testcontainers.Container {
	tb.Helper()
	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: "./test/integration/auxiliarycommandserver/Dockerfile",
			KeepImage:  false,
			BuildArgs:  f5BuildArgs(),
		},
		ExposedPorts: []string{"9095/tcp", "9096/tcp"},
		Networks: []string{
			containerNetwork.Name,
		},
		NetworkAliases: map[string][]string{
			containerNetwork.Name: {
				"managementPlaneAuxiliary",
			},
		},
		WaitingFor: wait.ForAll(
			wait.ForLog("Starting mock management plane gRPC server"),
			wait.ForMappedPort("9095/tcp"),
		),
	}

	return startContainerFromDockerfile(ctx, tb, req)
}

func StartMockCollectorStack(ctx context.Context, tb testing.TB,
	containerNetwork *testcontainers.DockerNetwork,
) *MockCollectorContainers {
	tb.Helper()

	otel := startContainerFromDockerfile(ctx, tb, testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    dockerContextPath,
			Dockerfile: "./test/mock/collector/mock-collector/Dockerfile",
			KeepImage:  false,
			BuildArgs:  f5BuildArgs(),
		},
		ExposedPorts: []string{"4317/tcp", "9090/tcp", "9775/tcp"},
		Networks:     []string{containerNetwork.Name},
		NetworkAliases: map[string][]string{
			containerNetwork.Name: {
				"otel-collector",
			},
		},
		Files: []testcontainers.ContainerFile{
			{
				HostFilePath:      "../../mock/collector/otel-collector.yaml",
				ContainerFilePath: "/etc/otel-collector.yaml",
				FileMode:          configFilePermissions,
			},
		},
		WaitingFor: wait.ForAll(
			wait.ForLog("Everything is ready. Begin running and processing data."),
			wait.ForMappedPort("4317/tcp"),
			wait.ForMappedPort("9775/tcp"),
		),
	})

	prometheus, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "prom/prometheus:latest",
			ExposedPorts: []string{"9090/tcp"},
			Networks:     []string{containerNetwork.Name},
			NetworkAliases: map[string][]string{
				containerNetwork.Name: {
					"prometheus",
				},
			},
			Files: []testcontainers.ContainerFile{
				{
					HostFilePath:      "../../mock/collector/prometheus.yaml",
					ContainerFilePath: "/etc/prometheus/prometheus.yaml",
					FileMode:          configFilePermissions,
				},
			},
			Cmd:        []string{"--config.file=/etc/prometheus/prometheus.yml"},
			WaitingFor: wait.ForHTTP("/-/ready").WithPort("9090/tcp"),
		},
		Started: true,
		Logger:  tcLog.TestLogger(tb),
	})
	testcontainers.CleanupContainer(tb, prometheus)
	require.NoError(tb, err)

	return &MockCollectorContainers{
		Otel:       otel,
		Prometheus: prometheus,
	}
}

func ToPtr[T any](value T) *T {
	return &value
}

// f5BuildArgs returns the DOCKER_REGISTRY and proxy build args used on GitHub Actions runners.
func f5BuildArgs() map[string]*string {
	args := make(map[string]*string)
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return args
	}
	if val := os.Getenv("DOCKER_REGISTRY"); val != "" {
		args["DOCKER_REGISTRY"] = ToPtr(val)
	}
	for _, name := range []string{"http_proxy", "https_proxy", "no_proxy"} {
		upper := strings.ToUpper(name)
		val := os.Getenv(upper)
		if val == "" {
			val = os.Getenv(name)
		}
		if val != "" {
			args[name] = ToPtr(val)
			args[upper] = ToPtr(val)
		}
	}

	return args
}

// ProxyExecEnv returns the runner's proxy settings for container Exec calls that need network access.
// It is applied per Exec, not to container Env, so agent traffic between test containers isn't proxied.
func ProxyExecEnv() []string {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return nil
	}
	var env []string
	for _, name := range []string{"http_proxy", "https_proxy", "no_proxy"} {
		upper := strings.ToUpper(name)
		val := os.Getenv(upper)
		if val == "" {
			val = os.Getenv(name)
		}
		if val != "" {
			env = append(env, name+"="+val, upper+"="+val)
		}
	}

	return env
}

// LogAndTerminateContainers asserts agent log invariants and dumps container logs on failure.
// Termination is handled by [testcontainers.CleanupContainer] registered at container startup.
//
//nolint:revive // expectNoErrorsInLogs flag is required
func LogAndTerminateContainers(
	ctx context.Context,
	tb testing.TB,
	mockManagementPlaneContainer testcontainers.Container,
	agentContainer testcontainers.Container,
	expectNoErrorsInLogs bool,
	auxiliaryMockManagementPlaneContainer testcontainers.Container,
) {
	tb.Helper()

	logReader, err := agentContainer.Logs(ctx)
	require.NoError(tb, err)
	defer logReader.Close()

	buf, err := io.ReadAll(logReader)
	require.NoError(tb, err)
	logs := string(buf)

	assertLogNotContains(tb, logs, "manifest file is empty",
		"Error reading manifest file found in agent log")
	if expectNoErrorsInLogs {
		assertLogNotContains(tb, logs, "level=ERROR", "agent log file contains logs at error level")
	}

	if !tb.Failed() && os.Getenv("TEST_RESULTS_DIR") == "" {
		return
	}

	tb.Log("======================== Logging Agent Container Logs ========================")
	tb.Log(logs)

	if mockManagementPlaneContainer != nil {
		logContainer(ctx, tb, "Mock Management", mockManagementPlaneContainer)
	}

	if auxiliaryMockManagementPlaneContainer != nil {
		logContainer(ctx, tb, "Auxiliary Mock Management", auxiliaryMockManagementPlaneContainer)
	}
}

// LogAndTerminateStack dumps container output for the full collector stack on failure.
// Termination is handled by [testcontainers.CleanupContainer] registered at container startup.
func LogAndTerminateStack(ctx context.Context, tb testing.TB,
	containers *MockCollectorContainers,
) {
	tb.Helper()

	if !tb.Failed() && os.Getenv("TEST_RESULTS_DIR") == "" {
		return
	}

	for _, entry := range []struct {
		container testcontainers.Container
		name      string
	}{
		{containers.Agent, "Agent"},
		{containers.Otel, "Otel Collector"},
		{containers.Prometheus, "Prometheus"},
	} {
		if entry.container != nil {
			logContainer(ctx, tb, entry.name, entry.container)
		} else {
			tb.Logf("Skipping log collection for %s: container is nil", entry.name)
		}
	}
}

// ExtractFileFromContainer copies a file from the container at the given path and returns its contents as a string.
func ExtractFileFromContainer(
	ctx context.Context,
	tb testing.TB,
	testContainer testcontainers.Container,
	containerPath string,
) string {
	tb.Helper()

	var fileContent io.ReadCloser
	totalTimeout := time.Duration(extractFileMaxAttempts) * extractFileRetryDelay

	assert.Eventually(tb, func() bool {
		var err error
		fileContent, err = testContainer.CopyFileFromContainer(ctx, containerPath)

		return err == nil
	}, totalTimeout, extractFileRetryDelay, "Failed to extract file %s", containerPath)

	if fileContent == nil {
		tb.Fatalf("Unable to extract file %s", containerPath)
	}

	defer func() {
		require.NoError(tb, fileContent.Close())
	}()

	content, err := io.ReadAll(fileContent)
	require.NoError(tb, err)
	content = bytes.TrimSpace(content)

	return string(content)
}

// ValidateContainerFiles compares files in the container to expected files on disk.
func ValidateContainerFiles(
	ctx context.Context,
	tb testing.TB,
	testContainer testcontainers.Container,
	files []ConfigFileDescriptor,
) {
	tb.Helper()

	for _, file := range files {
		config := ExtractFileFromContainer(ctx, tb, testContainer, file.ContainerPath)
		expectedConfig, err := os.ReadFile(file.ExpectedPath)
		require.NoError(tb, err)

		expectedConfig = bytes.TrimSpace(expectedConfig)
		assert.Equal(tb, string(expectedConfig), config, "Mismatch in file: %s", file.LogLabel)
	}
}

// AssertStringInContainerFile asserts that a string exists in a file inside the container.
func AssertStringInContainerFile(
	ctx context.Context,
	tb testing.TB,
	testContainer testcontainers.Container,
	containerPath string,
	searchString string,
) {
	tb.Helper()
	content := ExtractFileFromContainer(ctx, tb, testContainer, containerPath)
	assert.Contains(tb, content, searchString, "Expected phrase not found in file: %s", containerPath)
}
