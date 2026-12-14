# Functions Definition Language (FDL)

 OSCAR services are typically defined via the Functions Definition Language (FDL) to be deployed via the [OSCAR CLI](oscar-cli.md). Alternative approaches are using the web-based wizard in the [OSCAR Dashboard](usage-dashboard.md) or, for a programmatic integration, via the [OSCAR API](api.md). 

> ℹ️
>
> It is called _Functions Definition Language_ instead of _Services Definition Language_, because the definition was initially designed for [SCAR](https://github.com/grycap/scar), which supports Lambda functions.



Example:

```
functions:
  oscar:
  - oscar-test:
      name: plants
      memory: 2Gi
      cpu: '1.0'
      image: grycap/oscar-theano-plants
      script: plants.sh
      isolation_level: user
      visibility: restricted
      allowed_users: 
      - "62bb11b40398f7.......926@egi.eu"
      - "5e14d33ac4abc9.......463@egi.eu"
      input:
      - storage_provider: minio.default
        path: example-workflow/in
      output:
      - storage_provider: minio.default
        path: example-workflow/med
  - oscar-test:
      name: grayify
      memory: 1Gi
      cpu: '1.0'
      image: grycap/imagemagick
      script: grayify.sh
      interlink_node_name: vega-new-vk
      expose:
        min_scale: 3 
        max_scale: 7 
        port: 5000  
        cpu_threshold: 70 
        nodePort: 30500
        set_auth: true
        rewrite_target: true
        default_command: true
        health_path: "/"
      input:
      - storage_provider: minio.default
        path: example-workflow/med
      output:
      - storage_provider: minio.default
        path: example-workflow/res
      - storage_provider: onedata.my_onedata
        path: result-example-workflow
      - storage_provider: webdav.dcache
        path: example-workflow/res
  - oscar-model-serving:
      name: llminference
      memory: 6Gi
      cpu: '2.0'
      script: script.sh
      model_serving:
        llm_inference:
          source: "oci://ghcr.io/grycap/kserve-qwen2-5-05b-instruct:latest"
          args:
            - --dtype=auto
            - --enforce-eager
            - --enable-auto-tool-choice
            - --tool-call-parser=hermes

storage_providers:
  onedata:
    my_onedata:
      oneprovider_host: my_provider.com
      token: my_very_secret_token
      space: my_onedata_space
  webdav:
    dcache:
      hostname: my_dcache.com
      login: my_username
      password: my_password
  rucio:
    rucio:
      host: rucio_host
      auth_host: rucio_auth_host
      account: rucio_account
      rse: rucio_rse
      refresh_token: oidc_refresh_token
      oidc_audience: oidc_audience
      token_endpoint: oidc_token_endpoint

```

## Top level parameters

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `functions` </br> *[Functions](#functions)*                       | Mandatory parameter to define a Functions Definition Language file. Note that "functions" instead of "services" has been used in order to keep compatibility with [SCAR](https://github.com/grycap/scar) |
| `storage_providers` </br> *[StorageProviders](#storageproviders)* | Parameter to define the credentials for the storage providers to be used in the services                                                                                                                 |
| `clusters` </br> *map[string][Cluster](#cluster)*                 | Configuration for the OSCAR clusters that can be used as service's replicas, being the key the user-defined identifier for the cluster. Optional                                                         |

## Functions

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `oscar` </br> *map[string][Service](#service) array* | Main object with the definition of the OSCAR services to be deployed. The components of the array are Service maps, where the key of every service is the identifier of the cluster where the service (defined as the value of the entry on the map) will be deployed. |

## Service

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `name` </br> *string*                                             | The name of the service                                                                                                                                                                                                                                      |
| `cluster_id` </br> *string*                                       | Identifier for the current cluster, used to specify the cluster's StorageProvider in job delegations. OSCAR-CLI sets it using the _cluster_id_ from the FDL. Optional. (default: "")                                                                            |
| `image` </br> *string*                                            | Docker image for the service                                                                                                    |
| `vo` </br> *string*                                               | Virtual Organization (VO) in which the user creating the service is enrolled. (Required for multitenancy)                                                             |
| `allowed_users` </br> *string array*                    | Array of EGI UIDs to grant specific user permissions on the service. If empty, the service is considered as accessible to all the users with access to the OSCAR cluster. (Enabled since OSCAR version v3.0.0).                                                                                                                                                                |                                                                                                                 |
| `script` </br> *string*                                           | Local path to the user script that OSCAR executes inside the service container for each script-based invocation. Optional for HTTP-only services.                                                                                                                                                                                        |
| `file_stage_in` </br> *bool*                                      | Skip the download of the input files by the [faas-supervisor](https://github.com/grycap/faas-supervisor) (default: false)                                   |
| `image_pull_secrets` </br> *string array*                         | Array of Kubernetes secrets. Only needed to use private images located on private registries.                                                                                            |
| `memory` </br> *string*                                           | Memory limit for the service following the [kubernetes format](https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-memory). Optional (default: 256Mi)                                                           |
| `cpu` </br> *string*                                              | CPU limit for the service following the [kubernetes format](https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-cpu). Optional (default: 0.2)                                                                   |
| `enable_gpu` </br> *bool*                                         | Enable the use of GPU. Requires a device plugin deployed on the cluster (More info: [Kubernetes device plugins](https://kubernetes.io/docs/tasks/manage-gpus/scheduling-gpus/#using-device-plugins)). Optional (default: false) |
| `enable_sgx` </br> *bool*                                         | Enable the use of SGX plugin on the cluster containers. (More info: [SGX plugin documentation](https://sconedocs.github.io/latest/helm_sgxdevplugin/)). Optional (default: false) |
| `image_prefetch` </br> *bool*                                         | Enable the use of image prefetching (retrieve the container image in the nodes when creating the service). Optional (default: false) |
| `total_memory` </br> *string*                                     | Limit for the memory used by all the service's jobs running simultaneously. [Apache YuniKorn](https://yunikorn.apache.org)'s scheduler is required to work. Same format as Memory, but internally translated to MB (integer). Optional (default: "")                                          |
| `total_cpu` </br> *string*                                        | Limit for the virtual CPUs used by all the service's jobs running simultaneously. [Apache YuniKorn](https://yunikorn.apache.org)'s scheduler is required to work. Same format as CPU, but internally translated to millicores (integer). Optional (default: "")                               |
| `ephemeral_storage_request` </br> *string*                        | Request size for ephemeral storage following the [kubernetes format](https://kubernetes.io/docs/concepts/configuration/manage-compute-resources-container/#meaning-of-ephemeral-storage). Optional (default: "")                |
| `delegation` </br> *string*                                       | Mode of job delegation for replicas. Optional. Values: `static` (default), `random`, `load-based`, `topsis`.                                                                                                                    |
| `synchronous` </br> *[SynchronousSettings](#synchronoussettings)* | Struct to configure specific sync parameters. These settings are only applied on Knative ServerlessBackend. Optional.                                                                                                                                         |
| `expose` </br> *[ExposeSettings](#exposesettings)* | Allows to expose the API or UI of the application run in the OSCAR service outside of the Kubernetes cluster. Optional.                                                                                                                                         |
| `federation` </br> *[Federation](#federation)*                     | Federation configuration (topology, members, delegation, rescheduler threshold). Optional.                                                                                                                                                                  |
| `log_level` </br> *string*                                        | Log level for the [faas-supervisor](https://github.com/grycap/faas-supervisor). Available levels: NOTSET, DEBUG, INFO, WARNING, ERROR and CRITICAL. Optional (default: INFO)                                                                                                                              |
| `input` </br> *[StorageIOConfig](#storageioconfig) array*         | Array with the input configuration for the service. Optional                                                                                                                                                                                                 |
| `output` </br> *[StorageIOConfig](#storageioconfig) array*        | Array with the output configuration for the service. Optional                                                                                                                                                                                                |
| `environment` </br> *[EnvVarsMap](#envvarsmap)*                   | The user-defined environment variables assigned to the service. Optional                                                                                                                                                                                     |
| `annotations` </br> *map[string]string*                           | User-defined Kubernetes [annotations](https://kubernetes.io/docs/concepts/overview/working-with-objects/annotations/) to be set in job's definition. Optional                                                                                                |
| `labels` </br> *map[string]string*                                | User-defined Kubernetes [labels](https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/) to be set in job's definition. Optional                                                                                                          |
| `interlink_node_name` </br> *string*                              | Name of the virtual kubelet node (if you are using InterLink nodes) Optional 
| `isolation_level` </br> *string*                              |  Select the isolation level of the MinIO buckets: `SERVICE` or `USER` (`SERVICE` by default) Optional 
| `visibility` </br> *string*                              |  Select the visibility level of service: `private`, `restricted` or `public` (`private` by default) Optional 
| `mount` </br> *[MountSettings](#mountsettings)*                   | Configuration to mount a storage provider path inside the service container. Optional. 
| `volume` </br> *[VolumeSettings](#volumesettings)*       | Configuration for an OSCAR-managed persistent volume attached to the service. Optional. 
| `model_serving` </br> *[ModelServingSettings](#modelservingsettings)*       | Configuration for deploying an AI model using one of the available options ([`inference`](#inferencesettings) or [`llm_inference`](#llminferencesettings); other options may be added in the future). Optional. Depends on the cluster configuration.

## SynchronousSettings

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `mode` *string* | `script` (default) runs the user script through the supervisor. `http` uses the image entrypoint as a Knative HTTP server on `$PORT`. Incompatible with `interlink_node_name`, exposed services and model serving. |
| `min_scale` </br> *integer* | Minimum number of active replicas (pods) for the service. Optional. (default: 0)             |
| `max_scale` </br> *integer* | Maximum number of active replicas (pods) for the service. Optional. (default: 0 (Unlimited)) |

## Federation

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `group_id` </br> *string*                                       | Identifier for the federation group. Optional (default: service name). |
| `topology` </br> *string*                                       | Federation topology: `none`, `star`, `mesh`. Optional. |
| `delegation` </br> *string*                                     | Mode of job delegation for federation members. Optional. Values: `static` (default), `random`, `load-based`, `topsis`. |
| `rescheduler_threshold` </br> *integer*                         | Time (in seconds) that a job (with members) can be queued before delegating it. Optional. |
| `members` </br> *[Replica](#replica) array*                    | List of federation members to delegate jobs. Optional. |

## ExposeSettings

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `min_scale` </br> *integer*  | Minimum number of active replicas (pods) for the service. Optional. (default: 1)             |
| `max_scale` </br> *integer*  | Maximum number of active replicas (pods) for the service. Optional. (default: 10 (Unlimited)) |
| `api_port` </br> *integer*   | Port inside the container where the API is exposed. (value: 0 , the service will not be exposed.)             |
| `cpu_threshold` </br> *integer* | Percent of use of CPU before creating other pod (default: 80 max:100). Optional.  |
| `nodePort` </br> *integer* | Change the access method from the domain name to the public ip. Optional.   |
| `set_auth` </br> *bool* | Create credentials for the service, composed of the service name as the user and the service token as the password. (default: false). Optional.  |
| `auth_type` </br> *string* | Authentication middleware used when `set_auth` is enabled. Supported values are `basic` (default) and `forward`. `forward` is only supported for Gateway API/Traefik exposed services and delegates checks to OSCAR service authorization. Optional. |
| `rewrite_target` </br> *bool* | Controls the historical NGINX Ingress rewrite. If false, Ingress removes the OSCAR exposed-service prefix; if true, it preserves it (default: false). DNS-based HTTPRoutes always expose the container from `/` and ignore this option. Optional. |
| `default_command` </br> *bool* | Select between executing the container's default command and executing the script inside the container. (default: false). Optional.  |
| `health_path` </br> *string* | Change the service readiness and liveness check path/endpoint. (default: "/"). Optional.  |
| `probe_mode` </br> *string* | Probe path mode for exposed-service pod health checks. `legacy` (default) keeps current behavior; `direct` probes only `health_path` on the container without the OSCAR ingress prefix. Optional. |

## ModelServingSettings

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `inference` </br> *[InferenceSettings](#inferencesettings)* | Configuration for predictive models, deployed with KServe. Configure either `inference` or `llm_inference`, but not both. |
| `llm_inference` </br> *[LLMInferenceSettings](#llminferencesettings)* | Configuration for large language models using a vLLM-compatible runtime, deployed with KServe. Configure either `llm_inference` or `inference`, but not both. |

## InferenceSettings

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `model_format` </br> *string* | Model format expected by KServe. Required for `inference` configuration. Typical values include `onnx`, `sklearn`, `xgboost`, `pytorch`, `tensorflow`, `triton`, and `huggingface`. Each format has its own runtime, and available runtimes may vary depending on the cluster configuration. |
| `runtime_image` </br> *string* | Explicit KServe ServingRuntime name to use for `inference` services. Use if the model format are not enough. Optional. |
| `api_version` </br> *string* | Protocol version used by KServe predictors. Allowed values: `v1`, `v2`. Optional. (default: `v1`) |
| `source` </br> *string* | Model storage URI consumed by KServe (for example `hf://...`, `oci://...`, or other KServe-compatible URIs). Required. |
| `min_scale` </br> *integer* | Minimum number of replicas. Set to `0` to allow scale-to-zero, depending on the cluster configuration. Optional. (default: `1`) |
| `max_scale` </br> *integer* | Maximum number of predictor replicas. Optional. (default: `1`). If `min_scale` is greater than `max_scale`, OSCAR sets `max_scale` equal to `min_scale`. |
| `args` </br> *string array* | Command-line arguments passed to the KServe model container. Optional. |
| `set_auth` </br> *bool* | Enables authentication for the Model Serving route through Traefik ForwardAuth. Requires a Traefik Gateway API setup. Optional. (default: `true`) |

## LLMInferenceSettings

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `runtime_image` </br> *string* | Runtime image for `llm_inference` services. Optional. If omitted, OSCAR selects its default vLLM-based runtime image based. |
| `source` </br> *string* | Model storage URI consumed by KServe (for example `hf://...`, `oci://...`, or other KServe-compatible URIs). Required. |
| `min_scale` </br> *integer* | Minimum number of replicas. Must be at least `1`. Optional. (default: `1`) |
| `max_scale` </br> *integer* | Maximum number of predictor replicas. Optional. (default: `1`). If `min_scale` is greater than `max_scale`, OSCAR sets `max_scale` equal to `min_scale`. |
| `args` </br> *string array* | Command-line arguments passed to the KServe model container. Optional. |
| `set_auth` </br> *bool* | Enables authentication for the Model Serving route. Only uses `forward` authentication type that delegates checks to OSCAR service authorization. Requires a Traefik Gateway API setup. Optional. (default: `true`) |

## MountSettings
| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `storage_provider` </br> *string*  | Identifier of the storage provider. Optional.          |
| `path` </br> *string*  | Path to the folder that will be mounted. Optional.          |

## VolumeSettings
| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `name` </br> *string*        | Logical volume name. Optional when creating a new volume from the service definition; required when mounting an existing managed volume. Names must follow Kubernetes DNS-1123 rules. |
| `size` </br> *string*        | Requested volume size using Kubernetes quantity format (for example `1Gi`). Required when the service creates a new volume. |
| `mount_path` </br> *string*  | Absolute path inside the service container where the volume is mounted. Required when volume is set. |
| `lifecycle_policy` </br> *string*  | Lifecycle behavior for service-created volumes. Allowed values are `delete` (default) and `retain`. Ignored when mounting an existing volume. |

## Replica

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `type` </br> *string*               | Type of the replica to re-send events (can be `oscar` or `endpoint`)                                                                                                                             |
| `cluster_id` </br> *string*         | Identifier of the cluster as defined in the "clusters" FDL field. Only used if Type is `oscar`                                                                                                   |
| `service_name` </br> *string*       | Name of the service in the replica cluster. Only used if Type is `oscar`                                                                                                                         |
| `url` </br> *string*                | URL of the endpoint to re-send events (HTTP POST). Only used if Type is `endpoint`                                                                                                               |
| `ssl_verify` </br> *boolean*        | Parameter to enable or disable the verification of SSL certificates. Only used if Type is `endpoint`. Optional. (default: true)                                                                  |
| `priority` </br> *integer*          | Priority value to define delegation priority. Highest priority is defined as 0. If a delegation fails, OSCAR will try to delegate to another replica with lower priority. Optional. (default: 0) |
| `headers` </br> *map[string]string* | Headers to send in delegation requests. Optional                                                                                                                                                 |

## StorageIOConfig

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `storage_provider` </br> *string* | Reference to the storage provider defined in [storage_providers](#storageproviders). This string is composed by the provider's name (minio, s3, onedata, webdav, rucio) and the identifier (defined by the user), separated by a point (e.g. "minio.myidentifier") |
| `path` </br> *string*             | Path in the storage provider. In MinIO and S3 the first directory of the specified path is translated into the bucket's name (e.g. "bucket/folder/subfolder")                                                                                    |
| `suffix` </br> *string array*     | Array of suffixes for filtering the files to be uploaded. Only used in the `output` field. Optional                                                                                                                                              |
| `prefix` </br> *string array*     | Array of prefixes for filtering the files to be uploaded. Only used in the `output` field. Optional                                                                                                                                              |
| `lifecycle_policy` </br> *string* | Controls whether an input/output bucket created for the service is deleted when the service is deleted. Allowed values are `delete` (default) and `retain`. Optional. These policies only apply to the cluster's default MinIO provider. |

If multiple `input` or `output` entries refer to the same bucket with conflicting lifecycle policies, OSCAR applies the most restrictive policy. In this case, `delete` takes precedence over `retain`, so the shared bucket is deleted when the service is deleted.

## EnvVarsMap

| Field                                | Description                          |
| -------------------------------------| -------------------------------------|
|`variables` </br> *map[string]string* | Map to define the environment variables that will be available in the service container |
|`secrets` </br> *map[string]string* | Map to define the secret environment variables that will be available in the service container. They can also be managed at runtime through the [`/system/services/{serviceName}/secrets` API](api.md#oscar-api) without redeploying the service |

> ℹ️ For federated services, `secrets.refresh_token` is required. OSCAR Manager
> stores this value in the user namespace and does not mount it into service pods.
OSCAR also injects a small set of reserved environment variables in every service container:

| Variable | Description |
|----------|-------------|
| `OSCAR_SERVICE_NAME` | Service name. |
| `OSCAR_SERVICE_TOKEN` | Generated OSCAR service token. |
| `OSCAR_SERVICE_BASE_PATH` | Base exposed path: `/system/services/{service_name}/exposed` in default mode or `/` when using DNS in HTTPRoute mode (Ingress don't support DNS subdomains). It is an empty string for non-exposed services. |

These variables are managed by OSCAR and are available in addition to the user-defined entries declared in `environment.variables`.

### Using secrets in service definitions

The secrets stored by the service's owner through the [`PUT /system/secrets`](api.md#oscar-api) API can be referenced in the service definition with the `{{oscar.<KEY>}}` placeholder, where `<KEY>` is the name of a key in the owner's secret.

Two rules apply to the placeholder:

- It must be the **entire value** of a key in the `secrets` map; values that embed it as a substring are not resolved.
- The syntax is exact: the curly braces must enclose `oscar.<KEY>` with no spaces around it. `{{oscar.MY_KEY}}` resolves, while other forms such as `"prefix {{oscar.MY_KEY}}"` or `"{{ oscar.MY_KEY }}"` do not.

When a service is created or updated, OSCAR Manager resolves the placeholder against the owner's secret, stores the resulting values in a Kubernetes Secret **named after the service** (in the service's namespace), and injects it into all of the service's containers. The variables can therefore be used inside the application - including the `script` section - as regular environment variables:

```bash
# the secret is available in the container as a regular env var
echo "calling the upstream API with $MY_E2E_KEY"
```

> ❗️
>
> The `script` section is stored and executed as-is: OSCAR does not perform any templating on it. The only supported way to use a secret from the script is through an environment variable created by `environment.secrets`.

Other notes:

- Resolution happens when a service is created or updated, so if the value of a key changes afterwards, the service has to be updated again to pick up the new value.
- If a key does not exist in the owner's secret, the variable is set to an **empty string** and the deployment does not fail.
- The service's config map stores empty values for these keys; the real values only exist in the per-service Kubernetes Secret.

> ℹ️
>
> Managed persistent volumes for the same service are documented in [VolumeSettings](#volumesettings).

Example of a service definition using owner secrets:

```yaml
oscar:
  endpoint: http://localhost:8080
  auth_user: YOUR_USER
  auth_password: YOUR_PASSWORD
  ssl_verify: false

functions:
  oscar:
  - example-secret:
      name: secret-example
      image: debian:12
      visibility: public
      environment:
        variables:
          APP_NAME: secret-example
        secrets:
          MY_E2E_KEY: "{{oscar.MY_E2E_KEY}}"
          API_TOKEN: "{{oscar.API_TOKEN}}"
      script: |
        #!/bin/bash
        set -euo pipefail
        echo "service $APP_NAME is up"
        # the secret is reached from the script as a regular env var
        echo "MY_E2E_KEY is set (${#MY_E2E_KEY} chars)"
      output:
      - storage_provider: minio.default
        path: docs/{oscar.workspace.username}/secret-example/out
```

In this example the script reaches the secrets through plain environment variables. Note that the real values never appear in the service's config map: they are injected in the container from the per-service Kubernetes Secret.

## StorageProviders

| Field                                                            | Description                                                                                                                                    |
| ---------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `minio` </br> *map[string][MinIOProvider](#minioprovider)*       | Map to define the credentials for a MinIO storage provider, being the key the user-defined identifier for the provider                         |
| `s3` </br> *map[string][S3Provider](#s3provider)*                | Map to define the credentials for an Amazon S3 storage provider, being the key the user-defined identifier for the provider                     |
| `onedata` </br> *map[string][OnedataProvider](#onedataprovider)* | Map to define the credentials for a Onedata storage provider, being the key the user-defined identifier for the provider                       |
| `webdav` </br> *map[string][WebDavProvider](#webdavprovider)*    | Map to define the credentials for a storage provider accessible via WebDAV protocol, being the key the user-defined identifier for the provider |
| `rucio` </br> *map[string][RucioProvider](#rucioprovider)*    | Map to define the credentials for a Rucio storage provider, being the key the user-defined identifier for the provider |

## Cluster

| Field                        | Description                                 |
|------------------------------| --------------------------------------------|
| `endpoint`</br>*string*      | Endpoint of the OSCAR cluster API           |
| `auth_user`</br>*string*| Username to connect to the cluster (basic auth) |
|`auth_password`</br>*string*|Password to connect to the cluster (basic auth)|
|`ssl_verify`</br>*boolean*| Parameter to enable or disable the verification of SSL certificates|

## MinIOProvider

| Field                       | Description                                    |
|-----------------------------|------------------------------------------------|
| `endpoint` </br> *string* | MinIO endpoint                                   |
| `verify` </br> *bool* | Verify MinIO's TLS certificates for HTTPS connections|
| `access_key` </br> *string* | Access key of the MinIO server                 |
| `secret_key` </br> *string* | Secret key of the MinIO server                 |
| `region` </br> *string*     | Region of the MinIO server                     |

## S3Provider

| Field                       | Description                      |
| --------------------------- | -------------------------------- |
| `access_key` </br> *string* | Access key of the AWS S3 service |
| `secret_key` </br> *string* | Secret key of the AWS S3 service |
| `region` </br> *string*     | Region of the AWS S3 service     |

## OnedataProvider

| Field                             | Description                 |
| --------------------------------- | --------------------------- |
| `oneprovider_host` </br> *string* | Endpoint of the Oneprovider |
| `token` </br> *string*            | Onedata access token        |
| `space` </br> *string*            | Name of the Onedata space   |

## WebDAVProvider

| Field                     | Description               |
| ------------------------- | ------------------------- |
| `hostname` </br> *string* | Provider hostname. It only works with `https` protocol. Skip the protocol.       |
| `login` </br> *string*    | Provider account username |
| `password` </br> *string* | Provider account password |


## RucioProvider

| Field                     | Description               |
| ------------------------- | ------------------------- |
| `host` </br> *string* | Rucio Provider hostname. It only works with `https` protocol. Skip the protocol.       |
| `auth_host` </br> *string*    | Rucio authentication provider host |
| `account` </br> *string* | Rucio account |
| `rse` </br> *string* | Rucio rse |
| `refresh_token` </br> *string* | OIDC refresh token |
| `oidc_audience` </br> *string* | OIDC audience |
| `token_endpoint` </br> *string* | OIDC issue endpoint  |
