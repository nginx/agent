---
name: nginx-agent-testing
description: 'Unit tests, race detector, counterfeiter fakes, goleak checks, testcontainers integration suites, and local mock-server harness for NGINX Agent v3. Use when writing, running, or debugging tests.'
---

# NGINX Agent Testing

## Key Rules & `_test.go` Linters

- **Unit vs Race**: Run both `make unit-test` (`CGO_ENABLED=0`, includes `./pkg/...`) and `make race-condition-test` (`CGO_ENABLED=1 -race`, omits `./pkg/...` -- run `CGO_ENABLED=1 go test -race ./pkg/...` when editing `pkg/`). Fast single-package run: `CGO_ENABLED=0 go test -count=1 ./internal/<pkg>/...`.
- **Table test naming (`CONTRIBUTING.md`)**: Prefix every case name with `"Test 1: ..."`, `"Test 2: ..."`.
- **`.golangci.yml` on `_test.go`**:
  - `testifylint`: `assert.Equal(t, expected, actual)`; `require.*` before dereferencing; in `testify/suite` call `s.Equal(...)` / `s.Require().NoError(...)` **without** passing `s.T()`.
  - `thelper`: Helper functions take `t *testing.T` / `tb testing.TB` **first** and call `t.Helper()` on line 1.
  - `usetesting`: Use `t.TempDir()`, `t.Setenv()`, `t.Context()`.
  - `nlreturn` & `revive`: Blank line before `return` in multi-line blocks; `revive` complexity `<= 12` and `<= 5` args still apply to test helpers (`cyclop`/`goconst` are excluded on `*_test.go`).
- **Fakes & Fixtures**: Regenerate `//counterfeiter:generate` mocks via `go generate ./internal/<pkg>/...` (never edit `*fakes/`). Reuse `busfakes.NewFakeMessagePipe()`, `test/types/config.go` (`types.AgentConfig()`), `test/protos/`, `test/helpers/`, and `test/stub/logger.go`.
- **`goleak`**: `cmd/agent/package_test.go` and all custom OTel receivers enforce `goleak.VerifyTestMain(m)`. Always `defer plugin.Close(ctx)` / `Shutdown(ctx)` after `Init` / `Start`.

## Container Integration Tests & Local Harness

Integration suites (`test/integration/{managementplane,auxiliarycommandserver,installuninstall,nginxless,metrics,upgrade}`) use `testcontainers-go` and install the compiled Linux package from `./build/` -- **re-run `make local-deb-package` (or `rpm`/`apk`) after any agent Go code change**.

```bash
# Run one integration test after: make local-deb-package build-mock-management-plane-grpc
TEST_ENV="Container" CONTAINER_OS_TYPE=deb BUILD_TARGET="install-agent-local" \
  PACKAGES_REPO="packages.nginx.org" \
  PACKAGE_NAME="nginx-agent-$(git describe --match 'v[0-9]*' --abbrev=0 --tags | tr -d 'v')-SNAPSHOT-$(git rev-parse --short HEAD)" \
  BASE_IMAGE="docker.io/ubuntu:24.04" DOCKERFILE_PATH="./test/docker/nginx-oss/deb/Dockerfile" \
  IMAGE_PATH="/nginx/agent" TAG="agent_ubuntu_24.04" OS_VERSION="24.04" OS_RELEASE="ubuntu" \
  go test -v -timeout 10m -run TestConfigApplyTestSuite/TestConfigApply_Test1 ./test/integration/managementplane
```

For interactive source debugging without containers (writes `agent.log`, `otel.log`, `manifest.json`, and `opentelemetry-collector-agent*.yaml` under `build/run/`):

```bash
# Terminal 1: mock management plane
make run-mock-management-grpc-server MOCK_MANAGEMENT_PLANE_GRPC_ADDRESS=127.0.0.1:9092 MOCK_MANAGEMENT_PLANE_API_ADDRESS=127.0.0.1:9093
# Terminal 2: agent from source (or `make race-condition-dev`)
make dev
```
