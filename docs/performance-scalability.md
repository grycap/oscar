# OSCAR Footprint and Overhead

This page gives an order-of-magnitude view of the
control-plane footprint. Results may vary depending on the Kubernetes distribution, enabled
integrations, monitoring configuration, workload, and sampling method.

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
