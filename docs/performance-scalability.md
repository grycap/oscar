# OSCAR Footprint and Overhead

This page gives an order-of-magnitude view of the control-plane footprint and
uses an example workload to compare response times across OSCAR execution modes.
Results may vary depending on the Kubernetes distribution, enabled integrations,
monitoring configuration, workload, and sampling method.

## What is included?

The OSCAR Manager is the OSCAR-specific core service. Kubernetes is a required
platform dependency. Other components are required only for the corresponding
features or deployment choices. Monitoring is optional and is reported
separately so its cost is not mistaken for OSCAR's own footprint.

| Component | Role | Status for OSCAR |
| --- | --- | --- |
| OSCAR Manager (`oscar`) | OSCAR API and service management | Essential |
| Kubernetes control plane | Runs and orchestrates OSCAR and workloads | Essential platform dependency |
| Knative Serving and Kourier | Synchronous/serverless services and ingress | Optional; required for the selected Knative execution mode |
| Kueue | Workload admission and resource quotas | Optional |
| MinIO | Object storage and bucket-triggered workflows | Optional; required when using this in-cluster provider |
| KServe | Model-serving integrations | Optional |
| Prometheus monitoring stack | Metrics collection and querying | Optional |
| Grafana | Metrics dashboards | Optional |
| Loki | Log aggregation | Optional |
| Alloy | Metrics/log collection and forwarding | Optional |
| kube-state-metrics | Kubernetes object-state metrics | Optional |
| node-exporter | Node-level metrics | Optional |

The exact feature dependencies vary by deployment. For example, an OSCAR
installation that does not use Knative synchronous services or in-cluster MinIO
does not necessarily need those components.

## OSCAR's control plane services

These resource consumption observations were collected on a local Kubernetes
cluster deployed with Kind. They provide an approximate snapshot, not an
installation-time or production benchmark. CPU is observed usage, not a
reservation; memory is container working set / the Kubernetes metrics-server
reading. `requests` and `limits` are configuration, not measured consumption.

| Component group | Approx. CPU at rest | Approx. memory at rest | Notes |
| --- | ---: | ---: | --- |
| OSCAR Manager | ~2 mCPU average | ~74 MiB | Deployment requests 500m CPU and 512 MiB; no limits were declared. |
| Knative Serving + Kourier | ~13 mCPU | ~214 MiB | Includes the serving controllers and gateway. |
| Knative Operator | ~3 mCPU | ~188 MiB | Includes operator and operator webhook. |
| Kueue | ~4 mCPU | ~145 MiB | Controller manager. |
| MinIO | ~3 mCPU | ~206 MiB | Single in-cluster pod. |

### Monitoring stack breakdown

All components below are present in the `monitoring` namespace. Values are an
approximate point-in-time `kubectl top` snapshot, rounded to whole MiB.

| Monitoring component/container | Approx. memory |
| --- | ---: |
| Prometheus | 495 MiB |
| Prometheus config reloader | 24 MiB |
| Grafana | 707 MiB |
| Grafana dashboard sidecar | 93 MiB |
| Grafana datasource sidecar | 85 MiB |
| Loki | 171 MiB |
| Loki rules sidecar | 90 MiB |
| Loki gateway (NGINX) | 11 MiB |
| Alloy | 61 MiB |
| Alloy config reloader | 13 MiB |
| kube-prometheus-stack operator | 35 MiB |
| kube-state-metrics | 33 MiB |
| Prometheus node-exporter | 19 MiB |
| Monitoring namespace total | ~1.8 GiB (~31 mCPU average) |

The monitoring total is an **optional observability overhead**.

## Service invocation overhead

[AnyDoc](https://github.com/grycap/oscar-hub/tree/anydoc-http/crates/anydoc), a
service that converts documents to Markdown, was deployed in OSCAR for these
experiments. An external API running locally alongside OSCAR invoked the
service in four configurations.

- **Asynchronous with cold start.** The API submitted an asynchronous job, uploading the file to the MinIO bucket,
  polled for completion, and retrieved the Markdown from object storage. The
  measured response time included the cold start.
- **Synchronous script.** OSCAR forwarded the `/run` request to the Knative
  service. The OpenFaaS watchdog (`fwatchdog`) received the HTTP request and
  launched the FaaS Supervisor for that invocation. The supervisor ran the
  conversion script, and the watchdog returned its output in the HTTP response.
- **Synchronous native HTTP.** OSCAR forwarded the same `/run` request to
  the Knative service. The container started its own HTTP server from the
  image's entrypoint. That server handled requests and returned the Markdown
  directly, bypassing the watchdog and FaaS Supervisor.
  With `synchronous.min_scale: 0` and Knative scale-to-zero enabled, the service
  can scale to zero replicas when idle. The next request triggers a cold start.
- **Exposed HTTP service.** The API sent requests to the service's exposed
  HTTP endpoint.

For the local baseline, the API performed the conversion itself. The table
reports mean end-to-end response times over 40 API requests per PDF and
configuration, including the additional processing the external API performs
after conversion.

All four OSCAR service configurations used 1 CPU and 1 GiB of RAM.

| PDF size | Local mean (ms) | Async with cold start (ms) | Sync script (ms) | Sync native HTTP (ms) | Exposed HTTP service (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| 221 KB | 121 | 4,503 | 307 | 139 | 194 |
| 1 MB | 218 | 4,874 | 669 | 503 | 601 |
| 3.44 MB | 270 | 4,754 | 612 | 315 | 341 |
| 7.6 MB | 345 | 4,974 | 744 | 451 | 456 |
| 10.5 MB | 745 | 5,797 | 1,295 | 839 | 861 |

The 1 MB PDF showed a larger latency increase over local conversion than the
3.44 MB and 7.6 MB PDFs in both synchronous modes and in the exposed HTTP
configuration. Conversion work depends on the number of pages and their
contents as well as file size.

### Cold starts in synchronous invocations

In a separate experiment, the native synchronous HTTP service was configured
with Knative scale-to-zero enabled and `synchronous.min_scale: 0`. Five
cold-start requests through the external API with the 221 KB PDF averaged
**2,864 ms** end to end, including service startup, document conversion, and
subsequent processing by the external API.

### Added latency by execution mode

For each PDF, added latency is the mean response time for the OSCAR execution
mode minus the mean response time for local conversion of the same PDF. The
7.6 MB PDF provides a worked example with a local baseline of 345 ms. The
observed range shows how the difference varied across all five PDFs.

| OSCAR execution mode | Added latency for the 7.6 MB PDF (ms) | Observed range across all PDFs (ms) |
| --- | ---: | ---: |
| Async with cold start | 4,629 | 4,382–5,052 |
| Sync script | 399 | 186–550 |
| Sync native HTTP | 106 | 18–285 |
| Exposed HTTP service | 111 | 71–383 |

Native synchronous HTTP had the smallest increase over local conversion for
all five PDFs. These differences describe the latency observed by the calling
application across the full execution path. The asynchronous result includes
cold-start, polling, and result retrieval time. The comparatively high
asynchronous latency is primarily due to the default timing intervals used by
the Kubernetes scheduler; these platform-level waits are not controlled by OSCAR.
