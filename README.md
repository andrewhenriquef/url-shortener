# URL Shortener

A Go HTTP API for short links. It is a system-design study and a portfolio piece.

Long URLs are hard to share. After publication, they are hard to control. The owner of a link needs an expiry, a click count, and a way to take the link down. A visitor needs a fast redirect to the published destination. The operator needs a way to stop abuse without deleting the underlying data. The finished API must run as more than one instance. It must keep redirecting when the cache is down. It must rate-limit abuse across instances. That design is in [docs/go-url-shortener/PRD.md](docs/go-url-shortener/PRD.md). Every story follows the decisions in [docs/go-url-shortener/technical-baseline.md](docs/go-url-shortener/technical-baseline.md).

The program that runs today will host that API. It listens on a public port and on an ops port. It serves the two routes below. On SIGINT or SIGTERM, it stops both servers within 10 seconds.

## What is running

Callers use the public port. Probes use the ops port. `GET /healthz` is not on the public port. A seven-character path can later match a short code.

| Port | Who calls it | Route | Response |
|---|---|---|---|
| 8080 | callers | `GET /` | `200`, `Content-Type: application/json`, body `{"service":"url-shortener"}` |
| 9090 | probes | `GET /healthz` | `200`, body `ok` |

The program does not serve `GET /metrics`. The Kubernetes Service publishes only port 8080. The Deployment runs two replicas. Its probes call `GET /healthz` on port 9090.

An empty `HTTP_ADDR` uses `:8080`. An empty `METRICS_ADDR` uses `:9090`. Any other value, including whitespace, is used as written.

## Run

You need Docker. You need `kubectl` on the host for the port forward.

```sh
make cluster   # local AWS (Floci on 127.0.0.1:4566) and a k3s cluster
make deploy    # build url-shortener-api:dev, load it into the node, roll out k8s/api.yaml
make forward   # localhost:8080 -> public port, localhost:9090 -> ops port
```

```sh
curl -s localhost:8080/
curl -s localhost:9090/healthz
```

`make down` stops the cluster and Floci. Data in `.floci-data` stays until you delete that directory.

## API document

The OpenAPI document for the routes above is [api/openapi.yaml](api/openapi.yaml). The `openapi` check compares that file with the handlers. When it is stale, `make openapi` writes it again.

## Tests

```sh
make test
```

The local coverage minimum is 100%. On 2026-11-29 statement coverage of the current code was 100.0%. The finished API must reach 100% statement coverage. The thirteen Docker checks are in [docs/pipelines.md](docs/pipelines.md). The checks include format, lint, security, the image scan, and the OpenAPI document. Build the image with `make build` before the image scan. `make deploy` already does that build.

## Go style

New Go code follows the [Google Go Style Guide](https://google.github.io/styleguide/go/guide). Where that guide leaves a pattern open, follow the [Uber Go Style Guide](https://github.com/uber-go/guide/blob/master/style.md). `gofmt` formats the code. `goimports` groups the imports. Both run in the format check.
