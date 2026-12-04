---
name: nginx-agent-testing
description: 'Testing patterns for NGINX Agent v3 including Go unit tests, race detection, counterfeiter fakes, goleak goroutine checks, testcontainers integration suites, and benchmarks. Use when writing or running any tests in nginx-agent.'
---

# NGINX Agent Testing Patterns

## Test & Verification Commands

| Command | Purpose | Notes |
| --- | --- | --- |
| `make unit-test` | Run unit tests across `./internal/... ./api/... ./cmd/... ./pkg/...` (`CGO_ENABLED=0 -count=1`) | Filters `.pb.go`, `.gen.go`, `fake_`, `_utils.go`, and `test/` out of `build/test/coverage.out` |
| `make race-condition-test` | Run unit tests with `-race` (`CGO_ENABLED=1`) | Runs `./internal/... ./api/... ./cmd/...`; run `CGO_ENABLED=1 go test -race ./pkg/...` too if touching `pkg/` |
| `make lint` | `go vet`, `golangci-lint`, and `buf generate` | Enforces test linters (`testifylint`, `thelper`, `usetesting`) |
| `make integration-test` | Containerized integration tests (`installuninstall`, `nginxless`, `managementplane`, `auxiliarycommandserver`) | Builds local OS package + `build-mock-management-plane-grpc` first; requires Docker/Podman |
| `make official-image-integration-test` | Integration tests against official NGINX OSS/Plus container images | Uses `OFFICIAL_IMAGE_DOCKERFILE_PATH`; Plus requires `NGINX_LICENSE_JWT` |
| `make metrics-test` | OTel metrics integration tests (`./test/integration/metrics`) | Builds local package + `build-mock-management-otel-collector` |
| `make upgrade-test` | Package upgrade integration tests (`./test/integration/upgrade`) | Tests v2/older -> current upgrade & config migration |
| `make performance-test` | Run Go benchmarks (`-count 10 -bench=. -benchmem -run=^$`) | Writes `build/test/benchmark.txt`; compare via `make compare-performance-benchmark-results` (`benchstat`) |

During fast local iteration on a single package:

```bash
CGO_ENABLED=0 go test -v -count=1 ./internal/file/...
CGO_ENABLED=1 go test -race -count=1 ./internal/watcher/...
```

Before finishing, always run full `make unit-test` and `make race-condition-test`.

---

## Unit Test Conventions

### Numbered Table-Driven Tests (Required by `CONTRIBUTING.md`)

Prefix every table-driven test case `name` with `Test 1:`, `Test 2:`, etc.:

```go
func TestMyService_Validate(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expectedErr string
	}{
		{
			name:        "Test 1: valid config path in allowed directory",
			input:       "/etc/nginx/nginx.conf",
			expectedErr: "",
		},
		{
			name:        "Test 2: rejects path traversal outside allowed directory",
			input:       "/etc/nginx/../shadow",
			expectedErr: "file not in allowed directories",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := Validate(test.input)
			if test.expectedErr != "" {
				require.ErrorContains(t, err, test.expectedErr)

				return
			}

			require.NoError(t, err)
		})
	}
}
```

### Linter Rules Applied to `_test.go` (`.golangci.yml`)

- **`testifylint` (`enable-all: true`)**:
  - Use `require.NoError(t, err)` / `require.NotNil(t, x)` when subsequent lines dereference `x`, and `assert.Equal(t, expected, actual)` (expected first, actual second).
  - Use `assert.Empty` / `assert.Len` / `require.ErrorIs` / `require.ErrorContains` instead of manual `len()` or `err.Error()` string checks.
  - Inside `testify/suite` methods, call `s.Require().Equal(...)` or `s.Equal(...)` -- do **not** pass `s.T()` into `s.Equal(s.T(), ...)` (`suite-extra-assert-call: remove`).
- **`thelper`**: Every test helper function must place `t *testing.T` (or `tb testing.TB`) as its **first** parameter and call `t.Helper()` on its first line.
- **`usetesting`**: Prefer `t.TempDir()`, `t.Setenv()`, and `t.Context()` over manual `os.MkdirTemp` / `os.Setenv`.
- **`nlreturn`**: Leave a blank line before `return` in multi-statement blocks (`make format` fixes formatting, not all `nlreturn` cases).
- **`revive`**: Even though `cyclop` and `goconst` are excluded on `*_test.go`, `revive` (`cognitive-complexity <= 12`, `cyclomatic <= 12`, `argument-limit <= 5`) still runs on test helper functions -- keep test setup helpers small.

---

## Fakes, Fixtures, and Goroutine Leak Checks

### Counterfeiter Fakes (`*fakes/`)

Interfaces are mocked with `counterfeiter` v6 (`Makefile.tools`):

```go
//go:generate go run github.com/maxbrunsfeld/counterfeiter/v6@v6.11.2 -generate
//counterfeiter:generate . MyOperatorInterface
```

- Regenerate with `go generate ./internal/<pkg>/...` (or `go generate ./...`).
- Never hand-edit files under `*fakes/` (e.g. `commandfakes`, `nginxfakes`, `filefakes`, `grpcfakes`, `watcherfakes`, `v1fakes`, `hostfakes`).
- For bus plugin unit tests, use `busfakes.NewFakeMessagePipe()` (`internal/bus/busfakes`) and assert emitted messages via `messagePipe.Messages()`.

### Shared Test Helpers (`test/`)

Reuse existing builders rather than constructing verbose structs inline:

- `test/types/config.go` -- `types.AgentConfig()` baseline `*config.Config`
- `test/protos/` -- builders for `mpi.Resource`, `mpi.Instance`, `mpi.ConfigApplyRequest`, `mpi.FileOverview`, `mpi.ManagementPlaneRequest`, `mpi.DataPlaneResponse`
- `test/helpers/` -- TLS cert generation (`cert_utils.go`), temp NGINX configs (`config_utils.go`), free port helpers (`network_utils.go`), `slog` capture (`slog_utils.go`), `goleak` ignores (`goleak_utils.go`)
- `test/stub/logger.go` -- buffered `slog` logger for asserting log output

### Goroutine Leak Detection (`goleak`)

`cmd/agent/package_test.go` and every OTel receiver (`generated_package_test.go`) run `goleak.VerifyTestMain(m)`.

- Always call `defer plugin.Close(ctx)` (or `Shutdown(ctx)`) in unit tests that call `Init(ctx, messagePipe)` or `Start(ctx, host)`.
- Close idle HTTP client connections and stop tickers/watchers on context cancellation.

---

## Containerized Integration Tests (`test/integration/`)

Integration suites use `github.com/testcontainers/testcontainers-go` + `testify/suite`:

| Suite Package | Covers | Prerequisite Targets |
| --- | --- | --- |
| `test/integration/managementplane` | Connection, config upload, config apply & chunking, unreferenced files, file watcher, Plus API actions | `$(SELECTED_PACKAGE)` + `build-mock-management-plane-grpc` |
| `test/integration/auxiliarycommandserver` | Dual-plane read-only auxiliary server isolation | `$(SELECTED_PACKAGE)` + `build-mock-management-plane-grpc` |
| `test/integration/installuninstall` | Package install/uninstall scripts & service state | `$(SELECTED_PACKAGE)` + `build-mock-management-plane-grpc` |
| `test/integration/nginxless` | Agent MPI connection without NGINX installed | `$(SELECTED_PACKAGE)` + `build-mock-management-plane-grpc` |
| `test/integration/metrics` | End-to-end OSS & Plus OTel metric scraping into mock collector | `$(SELECTED_PACKAGE)` + `build-mock-management-otel-collector` |
| `test/integration/upgrade` | Upgrading from repo package to local package + config migration | `$(SELECTED_PACKAGE)` + `build-mock-management-plane-grpc` |

### Running a Single Integration Test Locally

After building the local deb package and mock management plane once (`make local-deb-package build-mock-management-plane-grpc`), run a specific suite/method by passing the same env vars as `Makefile` with `-run`:

```bash
TEST_ENV="Container" CONTAINER_OS_TYPE=deb BUILD_TARGET="install-agent-local" \
  PACKAGES_REPO="packages.nginx.org" \
  PACKAGE_NAME="nginx-agent-$(git describe --match 'v[0-9]*' --abbrev=0 --tags | tr -d 'v')-SNAPSHOT-$(git rev-parse --short HEAD)" \
  BASE_IMAGE="docker.io/ubuntu:24.04" \
  DOCKERFILE_PATH="./test/docker/nginx-oss/deb/Dockerfile" \
  IMAGE_PATH="/nginx/agent" TAG="agent_ubuntu_24.04" \
  OS_VERSION="24.04" OS_RELEASE="ubuntu" \
  go test -v -timeout 10m -run TestConfigApplyTestSuite/TestConfigApply_Test1 ./test/integration/managementplane
```

 Note: if you modify agent Go code, re-run `make local-deb-package` (or `local-rpm-package` / `local-apk-package` matching `OS_RELEASE`) before re-running integration tests -- containers install the compiled package from `./build/`, not live source files.
