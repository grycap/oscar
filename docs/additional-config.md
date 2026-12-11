# Additional configuration

To configure trusted image origins, OSCAR reads the `allowed_image_repositories` JSON array from an additional ConfigMap. Each entry is an image repository path: OSCAR compares the registry and complete repository path components, not substrings: `ghcr.io/grycap` permits `ghcr.io/grycap/imagemagick` (including tags and digests) but **not** `ghcr.io/grycap-other/image` or `other.example/ghcr.io/grycap/image`. A more specific entry such as `ghcr.io/grycap/imagemagick` permits that image and its subpaths, but not `ghcr.io/grycap/imagemagick-other`.

Entries are normalized before matching:

- Surrounding whitespace and trailing slashes are ignored (`ai4oshub/` is equivalent to `ai4oshub`).
- Tags and digests on an entry are dropped, so an entry names a repository path and permits every tag of that image; for example `linuxserver/code-server:4.146.0` is equivalent to `linuxserver/code-server`.
- Entries with an explicit registry keep the remaining path as-is. `docker.io/` and `index.docker.io/` refer to Docker Hub, so `docker.io/ai4oshub` permits `ai4oshub/model:1` as well as `docker.io/ai4oshub/model:1`, and `docker.io/library/ubuntu` permits `ubuntu:22.04`.
- Entries without a registry default to Docker Hub and follow Docker Hub image naming: an unqualified single-segment entry names a library image (`ubuntu` equals `library/ubuntu` and permits `ubuntu:22.04`), while a multi-segment entry names an owner path (`linuxserver/code-server` permits `linuxserver/code-server:4.146.0`).

FDL image fields are canonicalized with the same rules, so services that reference Docker Hub images without stating the registry (for example `image: ubuntu:22.04` or `image: ai4oshub/model:1`) match `docker.io`-based entries.

The following table shows the entry forms used on the ai4eosc cluster and what each one permits:

| Entry | Permits |
|---|---|
| `ghcr.io/grycap` | all `ghcr.io/grycap/**` images |
| `quay.io/docling-project` | all `quay.io/docling-project/**` images |
| `docker.io/ai4oshub` | all `docker.io/ai4oshub/**` images, including unqualified `ai4oshub/**` |
| `ai4oshub/` | the image `docker.io/library/ai4oshub` (trailing slash ignored) |
| `docker.io/library/ubuntu` | `ubuntu:*` and `library/ubuntu:*` images |
| `linuxserver/code-server:4.146.0` | every tag of `linuxserver/code-server`, including `:4.146.0` |
| `ghcr.io/open-webui` | all `ghcr.io/open-webui/**` images |
| `docker.io/bgeedb` | all `docker.io/bgeedb/**` images, including unqualified `bgeedb/**` |

If the ConfigMap is absent or the array is empty (`[]`), images are unrestricted. If the ConfigMap exists but its policy cannot be read or parsed, service creation and updates fail instead of silently disabling the restriction. Malformed entries (for example empty or whitespace-only values) in an existing ConfigMap are skipped with a warning, so a single invalid entry does not block services that match other valid entries. If the policy does not contain any valid entry, service creation is not blocked and the restriction is effectively disabled (a warning is logged).

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: config.yaml
  namespace: oscar
data:
  allowed_image_repositories: '["ghcr.io/grycap"]'
```

The administrator can also update the policy using `PUT /system/config` with Basic authentication. The endpoint validates that every entry normalizes to a Docker image repository path and rejects the request with a `400` listing the malformed entries (for example, empty or whitespace-only entries). Entries without a registry are accepted and default to Docker Hub. This example allows images from the `ghcr.io/grycap` owner only:

```sh
curl -X PUT -u '<admin-user>:<admin-password>' \
  -H 'Content-Type: application/json' \
  -d '{"allowed_image_repositories":["ghcr.io/grycap"]}' \
  'https://<oscar_endpoint>/system/config'
```

Additionally, this property can be added when creating an OSCAR cluster through the IM, which will automatically create the ConfigMap.

![allowed-prefixes](images/im-dashboard/im-additional-config.png)

Managed volumes do not require extra entries in this additional configuration file. Volume provisioning uses the cluster storage integration already configured for OSCAR.

MinIO bucket quotas also do not require entries in this additional
configuration file. Per-user MinIO quota settings are managed through
`/system/quotas/user/{userId}` and stored by OSCAR in each user's namespace.
