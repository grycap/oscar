# Experimental inference mesh

OSCAR manager can provision an optional two-site LLM completion router. Traefik
keeps its existing authorization and ordinary model route. Only exact
`/v1/completions` and `/v1/chat/completions` paths enter the router. A request
uses a ready local pod first, then at most one authenticated remote site if
local capacity is exhausted. Both sites must serve the same immutable model,
tokenizer and runtime contract. No shared pod network is required.

The manager reconciles the router Deployment, ConfigMap, two Services and
ForwardAuth Middleware on service creation/update and every 15 seconds for
opted-in services. Resources belong to the parent LLMInferenceService. The
router runs `oscar inference-mesh CONFIG.json` from the same OSCAR image in a
separate pod; there is no additional operator or CRD. It has no Kubernetes
credentials. KServe/KEDA owns model pod scaling, independently of routing.

## Enable

Build and publish this branch's OSCAR image using the usual release process.
Run the manager and routers with that image, preferably pinned by digest:

```sh
kubectl -n oscar set image deployment/oscar oscar=YOUR_OSCAR_IMAGE
kubectl -n oscar set env deployment/oscar \
  INFERENCE_MESH_ENABLE=true INFERENCE_MESH_IMAGE=YOUR_OSCAR_IMAGE
```

The feature flag defaults to **false**. The first implementation requires the
Knative backend, KServe LLMInferenceService, Traefik HTTPRoute and at least one
warm model pod. It supports a single model and one peer per service. Normal
services do not opt in automatically. KServe 0.21 is the source baseline for
the optional `spec.scaling.keda` configuration.

Model workers must expose `vllm:num_requests_running` and
`vllm:num_requests_waiting` gauges on their model port (8000). Missing or stale
metrics exclude a worker from admission. Workers with queued requests or at
least 95% reported KV cache utilization are also excluded. Set `slots` to the
desired concurrency per pod; this conservative limit is not a GPU benchmark.

The operator must provision a service-specific TLS CA and separate site
identities, with DNS SANs and client/server EKUs. In each service namespace,
create a Secret containing `tls.crt`, `tls.key`, `ca.crt`, and label it
`oscar.upv.es/inference-mesh=true`. Keep the private keys out of service JSON
and Git. Restrict permission to create or label these identity Secrets.

Expose only the router Service's **8443** peer port to its approved partner
through a private L4 endpoint or TLS passthrough. Provision this network path
separately; the manager never creates a public LoadBalancer automatically.
The public **8080** port is reached through Traefik and independently checks
each bearer with OSCAR's HTTPS authorization endpoint. Use certificates
trusted by the router image; do not disable certificate validation. Namespace
policies must allow the intended ingress, model metrics, DNS, OSCAR auth and
peer traffic, while preventing unauthorized direct access to model pods.

Submit the following fields as part of the usual service JSON through the
manager API. Use the same `mesh` policy on the two sites; OSCAR's federation
provisioning rewrites `cluster_id` and the worker service name. Register both
clusters through the existing `clusters` field. The `sites` URLs are
service-specific mTLS endpoints, not OSCAR management URLs.

```json
{
  "name": "stories-a",
  "cluster_id": "a",
  "federation": {
    "topology": "mesh",
    "members": [{"type": "oscar", "cluster_id": "b", "service_name": "stories-b"}]
  },
  "model_serving": {
    "llm_inference": {
      "source": "YOUR_IMMUTABLE_MODEL_URI",
      "set_auth": true,
      "min_scale": 1,
      "max_scale": 2,
      "mesh": {
        "model": "stories",
        "revision": "YOUR_WEIGHTS_TOKENIZER_RUNTIME_DIGEST",
        "slots": 1,
        "tls_secret": "stories-mesh-identity",
        "sites": {
          "a": {"url": "https://stories-a.example.org:8443", "dns": "stories-a.example.org"},
          "b": {"url": "https://stories-b.example.org:8443", "dns": "stories-b.example.org"}
        }
      }
    }
  }
}
```

Use a CLI whose OSCAR service types include these fields; older CLI versions
may silently discard them. Verify the persisted JSON with the manager API.
The example is a service fragment: include the usual script/resources and
cluster registrations required by your installation.

Invoke the usual protected model URL with `Authorization: Bearer YOUR_TOKEN`
and `"model":"stories"`. The final router substitutes the local KServe model
name. It removes caller credentials before forwarding inference. The peer
authorizes the originating service identity, not the original user. A revision
string is an operator assertion, not remote model attestation.

## Optional KEDA scaling

`max_scale` alone still selects fixed replicas for LLM services. To opt in to
KServe-owned KEDA scaling, add this object inside `llm_inference`:

```json
{
  "keda": {
    "server_address": "http://prometheus.monitoring.svc:9090",
    "query": "sum(vllm:num_requests_waiting{namespace=\"YOUR_NAMESPACE\",model_name=\"YOUR_LOCAL_MODEL\"})",
    "threshold": "1"
  }
}
```

Install compatible KEDA/Prometheus components and configure scraping first.
OSCAR writes `spec.scaling` with the service's min/max bounds and removes
`spec.replicas` on both create and update. Never add another scaler to the
child Deployment. Choose a query accounting for offered or offloaded demand
where necessary: strict admission/offloading may otherwise hide demand from
local queue metrics. The router itself does not provision pods.

## Disable and rollback

To opt one service out, remove `mesh` from its complete service JSON and update
it. The manager restores the ordinary model route before removing router
resources. To disable the feature across the cluster:

```sh
kubectl -n oscar set env deployment/oscar INFERENCE_MESH_ENABLE=false
```

After the manager restarts, its repair loop restores opted-in routes and
removes the routers. Verify the affected HTTPRoutes and absence of `*-mesh`
Deployments before considering rollback complete. Existing service mesh
configuration is retained, so enabling the flag again recreates routers.
Operator-owned identities and L4 endpoints are retained. Removing `keda` is
a separate service update and restores fixed `min_scale` replicas.

## Failure behavior and validation boundary

Capacity samples expire after two seconds. Local and peer probes run off the
request path. The destination rechecks capacity; no room yields 503 with
Retry-After. An admitted transport failure returns 502 or interrupts the
stream. The router never replays an admitted POST. Loss of a peer does not
block a healthy local request. This is inference offloading, not migration of
an in-progress generation.

Membership and identity changes trigger a Recreate rollout. Revocation is
effective after the old router terminates; it is not instantaneous. Use an
operator network block for urgent revocation. A router failure can interrupt
active streams. The current two-minute stream budget and 15-second upstream
header timeout require tuning before long GPU inference workloads.

Router admission/authorization and fake Kubernetes lifecycle tests cover the
manager integration; see [validation](inference-mesh-validation.md). They do
not replace a deployment test. Validate this branch in staging: create/update/
delete and flag rollback; real Traefik bearer/OIDC permissions; peer TLS
identities and revocation; overlapping streams and 503 admission; site loss;
KServe-owned scaling; then GPU/vLLM, WAN and production IdP behavior. Neither
VM elasticity nor DEEPaaS/Nomad integration is included.
