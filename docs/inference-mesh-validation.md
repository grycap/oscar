# Manager integration validation

Source base: `devel` commit `48210360d342692e1e5a8f18be8dfabf81d7bd65`.
Local checks: 3 December 2026. No image was published and no cluster was
changed for these checks.

The following checks passed:

```sh
go test -p 1 ./pkg/types ./pkg/inferencemesh ./pkg/backends
go test -p 1 ./pkg/handlers -run 'TestValidateServiceCreation|TestValidateServiceUpdateModelServingErrors|TestMakeUpdateHandlerValidatesModelServingUpdates|TestMakeConfigHandler' -count=1
go test -race -p 1 ./pkg/inferencemesh
go vet -p 1 ./pkg/inferencemesh ./pkg/types ./pkg/backends ./pkg/handlers
go build -p 1 -o /tmp/oscar-inference-mesh-manager .
```

Tests cover concurrent slot admission, metric expiry/saturation, per-request
authorization, stripping caller credentials, local-first streaming, a single
offload hop, no replay after an admitted transport failure, peer identity
checks, fake Kubernetes create/repair/opt-out, federation membership removal,
and KEDA configuration on model creation/update/opt-out. No live TLS handshake
or remote cluster was exercised by these unit tests.

The full handlers and utils suites could not complete because existing tests
open local TCP listeners, which this execution environment forbids. The
affected handlers' validation tests above passed. Initial parallel compilation
also exhausted temporary disk space; serial compilation completed using the
available module cache. A Go VCS metadata cache write produced a read-only
filesystem warning during the build.

The full MkDocs build was unavailable: the installed environment lacks the
Material theme and `render_swagger` plugin (the default Python environment
also has an incompatible Jinja version). Documentation YAML, JSON examples
and local links were checked independently. No dependencies were installed.

Before enabling outside staging, repeat the deployment checks in
[the runbook](inference-mesh.md#failure-behavior-and-validation-boundary),
including actual Traefik/KServe authorization, operator-provided mTLS
identities and L4 endpoints, flag rollback, model pod scaling, WAN and GPU.
