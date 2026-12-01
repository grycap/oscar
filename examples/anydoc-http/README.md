# Synchronous PDF extraction with AnyDoc

This Knative service loads AnyDoc once per replica. Send a native PDF of up to
16 MB to receive Markdown. The first request after scale-to-zero waits for the
replica to start. The example runs without hosted OCR.

From this directory, build the image and push it to a registry reachable from
the cluster. The example FDL uses the registry of a local Kind installation.

```sh
docker build -t localhost:5001/anydoc-http:local .
docker push localhost:5001/anydoc-http:local
```

For a disposable cluster created by OSCAR's Kind installer, the node already
has a mirror for `localhost:5001`. Tell Knative to leave tag resolution to
the node. Preserve the existing registry list:

```sh
registries=$(kubectl -n knative-serving get cm config-deployment -o json |
  jq -r '.data["registries-skipping-tag-resolving"] // "kind.local,ko.local,dev.local"')
kubectl -n knative-serving patch cm config-deployment --type=merge \
  -p "$(jq -nc --arg list "$registries,localhost:5001" '{data:{"registries-skipping-tag-resolving":$list}}')"
```

Set `OSCAR_ENDPOINT` and `OSCAR_ACCESS_TOKEN` to your OSCAR URL and management
access token. Use a client that supports `synchronous.mode`. Older oscar-cli
versions require a script and discard unknown fields. With Python and PyYAML,
you can deploy the service definition directly through the OSCAR API:

```sh
python3 -c 'import json,yaml; print(json.dumps(yaml.safe_load(open("fdl.yaml"))["functions"]["oscar"][0]["local"]))' |
  curl --fail-with-body -H "Authorization: Bearer $OSCAR_ACCESS_TOKEN" \
    -H 'Content-Type: application/json' --data-binary @- "$OSCAR_ENDPOINT/system/services"
```

Read the service token and invoke the service with a PDF:

```sh
SERVICE_TOKEN=$(curl -fsS -H "Authorization: Bearer $OSCAR_ACCESS_TOKEN" \
  "$OSCAR_ENDPOINT/system/services/anydoc-http" | jq -er .token)
curl --fail-with-body -H "Authorization: Bearer $SERVICE_TOKEN" \
  -H 'Content-Type: application/pdf' --data-binary @paper.pdf \
  "$OSCAR_ENDPOINT/run/anydoc-http" -o paper.md
```

If you use a private CA, configure curl to trust it.
