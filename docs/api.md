# OSCAR API 

OSCAR exposes a secure REST API available at the Kubernetes master's node IP
through an Ingress Controller or a Gateway API HTTPRoute. This API has been described following the
[OpenAPI Specification](https://www.openapis.org/) and it is available below.

> ℹ️
>
> The bearer token used to run a service can be either the OSCAR [service access token](invoking-sync.md#service-access-tokens) or the [user's Access Token](integration-egi.md#obtaining-an-access-token) if the OSCAR cluster is integrated with EGI Check-in.

The `/system/quotas` endpoints report CPU, memory, volume, and MinIO bucket
quota information when those subsystems are enabled. Administrators can update
per-user MinIO bucket limits through `/system/quotas/user/{userId}` by setting
the `minio.buckets` and `minio.storage_per_bucket` fields.

When a request would push a user over their MinIO bucket quota, the service
and bucket creation endpoints (`/system/services` and `/system/buckets`)
respond with `403 Forbidden` and a machine-readable JSON body:

```json
{
  "status": "error",
  "code": "QuotaExceeded",
  "error": "MinIO bucket quota exceeded for user <userId>: limit <limit>, current <current>, requested new buckets <requested>",
  "details": {
    "owner": "<userId>",
    "limit": <limit>,
    "current": <current>,
    "requested": <requested>
  }
}
```

The `/system/secrets` endpoints manage the service environment secrets without
redeploying the service:

- `GET /system/secrets` returns the list of the secret keys stored in the
  current user's secret as a JSON array (key names only, no values). It
  responds with `404 Not Found` if the user has no secret yet.
- `GET /system/secrets?key=API_KEY` returns the value of a secret key stored in
  the current user's secret (404 if it does not exist).
- `POST /system/secrets` adds new secret keys to the current user's secret,
  creating the secret if it does not exist. The secrets are provided as a
  JSON object and the response is `204 No Content` on success. The request
  is rejected with `409 Conflict` if any of the requested keys already
  exists in the secret, so none of the keys are stored.
- `PUT /system/secrets` updates the values of the given secret keys in the
  current user's secret: the user's secret and every given key must already
  exist, otherwise the request is rejected with `404 Not Found` and no
  value is stored. The secrets are provided as a JSON object and the
  response is `204 No Content` on success. The request is rejected with
  `400 Bad Request`
- `DELETE /system/secrets?key=API_KEY` removes the secret keys stored in the
  current user's secret (the `key` parameter can be repeated to remove
  several keys at once). The response is `204 No Content` on success and
  `404 Not Found` if the user has no secret or any of the requested keys is
  not stored in it. When the last key is removed, the secret itself is
  deleted. Without the `key` parameter the request is rejected with
  `400 Bad Request`. The request is rejected with

The service read and list endpoints (`GET /system/services` and
`GET /system/services/{service}`) also include the `environment.secrets` field
in the service JSON with the current values, but only when the authenticated
user is the owner of the service; any other caller receives the service
without that field.

```bash
# Get the key list of the secrets of the current user
curl -H "Authorization: Bearer YOUR_TOKEN" \
     "https://oscar-cluster-remote/system/secrets"

# Get a secret of the current user
curl -H "Authorization: Bearer YOUR_TOKEN" \
     "https://oscar-cluster-remote/system/secrets?key=API_KEY"

# Add or update secrets of the current user
curl -X PUT "https://oscar-cluster-remote/system/secrets" \
     -H "Authorization: Bearer YOUR_TOKEN" \
     -H "Content-Type: application/json" \
     -d '{"API_KEY":"new-value","ANOTHER_KEY":"another-value"}'

# Create secrets of the current user (fails with 409 Conflict if a key already exists)
curl -X POST "https://oscar-cluster-remote/system/secrets" \
     -H "Authorization: Bearer YOUR_TOKEN" \
     -H "Content-Type: application/json" \
     -d '{"API_KEY":"new-value","ANOTHER_KEY":"another-value"}'

# Remove a secret key of the current user
curl -X DELETE -H "Authorization: Bearer YOUR_TOKEN" \
     "https://oscar-cluster-remote/system/secrets?key=API_KEY"

# Remove several secret keys of the current user at once
curl -X DELETE -H "Authorization: Bearer YOUR_TOKEN" \
     "https://oscar-cluster-remote/system/secrets?key=API_KEY&key=ANOTHER_KEY"


> ❗️
> If you have basic authentication, replace `-H "Authorization: Bearer ..."` with `-u "user:password"`, cURL automatically generates the `Authorization: Basic [Base64]` header.

!!swagger swagger.yaml!!
