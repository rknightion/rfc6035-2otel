---
kind: guide
reader: operator
---

# Getting started

The listener needs a UDP port reachable from the reporting endpoints and an OTLP
metrics-and-logs destination. Start from the tracked example configuration:

```sh
workdir=$(mktemp -d)
cp config.example.yaml "$workdir/config.yaml"
```

Set `otlp.endpoint` in `"$workdir/config.yaml"` to the base endpoint of a collector or
backend, then configure the sender addresses you want to name. Sender names are stable
metric values; they must be a small, explicit registry. The registry does not restrict
which senders can report. See [Security](security.md) for network access controls.

## Run a local binary

Build and inspect the version:

```sh
just build
./bin/rfc6035-2otel --version
```

Start the binary after setting a reachable OTLP endpoint:

```sh
./bin/rfc6035-2otel --config "$workdir/config.yaml"
```

The process binds `0.0.0.0:5060` by default. On `SIGINT` or `SIGTERM`, it waits up to
`200ms` for the active UDP read to return and `500ms` for in-flight datagrams, then gives
its OTLP providers up to `9.3s` to shut down and flush. A report still processing after
the drain timeout may not be exported.

## Container and Helm

The published image is `ghcr.io/rknightion/rfc6035-2otel`; use a release tag in
production, mount configuration read-only, and expose UDP port 5060. The OCI chart is
`oci://ghcr.io/rknightion/charts/rfc6035-2otel`. Its default Service is a UDP
`LoadBalancer` and requests source-address preservation with
`externalTrafficPolicy: Local`. Confirm that the target provider supports UDP load
balancers and that this locality trade-off has enough ready endpoints. The chart README
documents values, including sender configuration and secret handling for OTLP headers.

## Liveness probe

The image and reference Compose deployment use `-healthcheck auto`. Set
`RFC6035_2OTEL_CONFIG_FILE` to the mounted YAML path inside the container so the
service and probe share the same [configuration](configuration.md). Docker runs the
probe separately and does not pass it the service's `-config` flag. If you override
that flag, set the environment variable to the same path. Restart the service after
editing the file because the probe reads it on each run.

The probe uses the configured UDP port and address, substituting IPv4 or IPv6
loopback for a wildcard bind. To probe a specific listener without loading any
configuration, use `-healthcheck <host>:<port>`. Both modes send a SIP `OPTIONS` probe to a
running listener and expect its deliberate `405 Method Not Allowed` response. This checks
UDP reachability and the SIP response path; it does not prove that an OTLP backend
received telemetry.
