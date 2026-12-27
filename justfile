set shell := ["bash", "-euo", "pipefail", "-c"]

import 'semconv.just'

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
commit := `git rev-parse HEAD 2>/dev/null || echo unknown`
build_date := `date -u +%Y-%m-%dT%H:%M:%SZ`
ldflags := "-s -w -X main.version=" + version + " -X main.commit=" + commit + " -X main.buildDate=" + build_date
tools_dir := justfile_directory() + "/.tools"
chart_dir := "charts/rfc6035-2otel"

# Keep this aligned with the version in .github/workflows/ci.yml's lint job.
# renovate: datasource=go depName=github.com/golangci/golangci-lint/v2
golangci_lint_version := "v2.16.0"
# renovate: datasource=go depName=golang.org/x/tools
deadcode_version := "v0.54.0"
# renovate: datasource=go depName=github.com/norwoodj/helm-docs
helm_docs_version := "v1.16.1"
# Keep this aligned with the vulnerability job in .github/workflows/ci.yml.
# renovate: datasource=go depName=golang.org/x/vuln
govulncheck_version := "v1.11.0"
# Keep this aligned with the snapshot action in .github/workflows/ci.yml.
# renovate: datasource=go depName=github.com/goreleaser/goreleaser/v2
goreleaser_version := "v2.20.7"
golangci_lint_dir := tools_dir + "/golangci-lint-" + golangci_lint_version
deadcode_dir := tools_dir + "/deadcode-" + deadcode_version
helm_docs_dir := tools_dir + "/helm-docs-" + helm_docs_version

# Show the task surface.
default:
    @just --list </dev/null

# Install repo-local tooling (idempotent; network access required).
setup: _install-golangci-lint _install-deadcode _install-helm-docs
    go mod download
    uv sync --locked

# Warm the locked Go build, race-test and vulnerability tool caches for Cursor Cloud.
[script('bash')]
cloud-bootstrap: setup
    set -euo pipefail
    scratch="$(mktemp -d)"
    trap 'rm -rf "$scratch"' EXIT
    go build -mod=readonly ./...
    CGO_ENABLED=1 go test -mod=readonly -race -c -o "$scratch/" ./...
    GOBIN="$scratch" go install golang.org/x/vuln/cmd/govulncheck@{{ govulncheck_version }}

# Install the pinned linter used by just lint.
[private]
_install-golangci-lint:
    mkdir -p {{ golangci_lint_dir }}
    test -x {{ golangci_lint_dir }}/golangci-lint || GOBIN={{ golangci_lint_dir }} go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@{{ golangci_lint_version }}

# Install the pinned deadcode analyser used by just lint.
[private]
_install-deadcode:
    mkdir -p {{ deadcode_dir }}
    test -x {{ deadcode_dir }}/deadcode || GOBIN={{ deadcode_dir }} go install golang.org/x/tools/cmd/deadcode@{{ deadcode_version }}

# Install the pinned Helm documentation generator.
[private]
_install-helm-docs:
    mkdir -p {{ helm_docs_dir }}
    test -x {{ helm_docs_dir }}/helm-docs || GOBIN={{ helm_docs_dir }} go install github.com/norwoodj/helm-docs/cmd/helm-docs@{{ helm_docs_version }}

# Format Go and Python sources in place.
[group('dev')]
fmt:
    gofmt -w $(find . -name '*.go' -not -path './vendor/*')
    uv run --locked ruff format

# Verify Go, Python and justfile formatting without mutating sources.
[group('check')]
[no-exit-message]
fmt-check:
    files="$(gofmt -l $(find . -name '*.go' -not -path './vendor/*'))"; test -z "$files" || { echo "Go files require formatting:"; echo "$files"; exit 1; }
    just --fmt --check </dev/null
    uv run --locked ruff format --check

# Run Go and Python lint checks.
[group('check')]
[no-exit-message]
lint: _install-golangci-lint lint-python deadcode
    {{ golangci_lint_dir }}/golangci-lint run ./...

# Fail if whole-program reachability analysis finds unreachable Go functions.
[group('check')]
[no-exit-message]
deadcode: _install-deadcode
    out="$({{ deadcode_dir }}/deadcode -test ./...)"; test -z "$out" || { echo "Unreachable Go functions found:"; echo "$out"; exit 1; }

[private]
lint-python:
    uv run --locked ruff check

# Type-check the Python helpers and their tests.
[group('check')]
[no-exit-message]
typecheck:
    uv run --locked ty check

# Run go vet.
[group('check')]
[no-exit-message]
vet:
    go vet ./...

# Run the Go race tests and Python unit tests; filter="Name" narrows the Go run.
[group('check')]
[no-exit-message]
test filter="": test-python
    if [ -n "{{ filter }}" ]; then CGO_ENABLED=1 go test -race -run '{{ filter }}' ./...; else CGO_ENABLED=1 go test -race ./...; fi

# Verify go.mod and go.sum need no changes.
[group('check')]
[no-exit-message]
tidy-check:
    go mod tidy -diff

# Apply go mod tidy.
[group('dev')]
tidy:
    go mod tidy

# Regenerate Grafana dashboard and alert-rule resources from the signal catalog.
[group('gen')]
gen:
    cd grafana && uv run --locked python build_dashboard.py
    cd grafana && uv run --locked python build_rules.py

# Verify generated Grafana resources and run the generator and deploy-script unit tests.
[group('check')]
[no-exit-message]
gen-check: gen-drift-check test-python

[private]
gen-drift-check:
    cd grafana && { uv run --locked python build_dashboard.py --check && uv run --locked python build_rules.py --check; } || { status=$?; echo 'If generated files drifted, edit the signal catalog or builders and run just gen.' >&2; exit "$status"; }

[private]
test-python:
    cd grafana && uv run --locked python -m unittest discover -s tests -t . -q
    uv run --locked python -m unittest discover -s scripts/tests -v

# Compile the binary into bin/.
[group('build')]
build:
    go build -trimpath -ldflags "{{ ldflags }}" -o bin/rfc6035-2otel ./cmd/rfc6035-2otel

# Scan dependencies for known vulnerabilities.
[group('check')]
[no-exit-message]
vuln:
    go run golang.org/x/vuln/cmd/govulncheck@{{ govulncheck_version }} ./...

# Run the RFC 6035 report parser fuzz smoke test for ten seconds.
[group('check')]
[no-exit-message]
fuzz:
    go test ./internal/vqreport -run='^$' -fuzz='^FuzzParse$' -fuzztime=10s

# Run the complete local gate.
[group('check')]
check: fmt-check lint typecheck vet test tidy-check gen-check build vuln fuzz

# Build a snapshot release; requires cross-compilation.
[group('build')]
[no-exit-message]
snapshot:
    go run github.com/goreleaser/goreleaser/v2@{{ goreleaser_version }} release --snapshot --clean --skip=publish,sign,sbom,docker

# Build a local image for smoke testing; requires a Docker daemon.
[group('build')]
image tag="rfc6035-2otel:dev":
    docker build --build-arg VERSION={{ version }} --build-arg COMMIT={{ commit }} --build-arg BUILD_DATE={{ build_date }} -t {{ tag }} .

# Run the CI-only superset of the local gate.
[group('check')]
ci: check snapshot image

# Lint and render the Helm chart.
[group('check')]
[no-exit-message]
helm-lint:
    helm lint {{ chart_dir }}
    helm template rfc6035-2otel {{ chart_dir }} > /dev/null

# Regenerate the Helm chart README from chart metadata.
[group('gen')]
helm-docs: _install-helm-docs
    {{ helm_docs_dir }}/helm-docs --chart-search-root charts

# Verify the Helm chart README has no generated-content drift.
[group('check')]
[no-exit-message]
helm-docs-check: helm-docs
    git diff --exit-code {{ chart_dir }}/README.md

# Remove reproducible build output and downloaded tools.
[group('build')]
clean:
    rm -rf bin {{ tools_dir }}

# GitHub issues and the rknightion Project; maintainers only (needs the tracker tools and credentials)
[group('tracker')]
[positional-arguments]
tracker *args:
    #!/usr/bin/env bash
    set -euo pipefail
    export TRACKER_REPO=rknightion/rfc6035-2otel TRACKER_PROJECT_OWNER=rknightion TRACKER_PROJECT=7
    export TRACKER_ISSUE_IDENTITY=app TRACKER_PROJECT_IDENTITY=user
    exec tracker-with-token "$@"

# print the issue a legacy board id (VQR-0001) became
[group('tracker')]
issue id:
    TRACKER_REPO=rknightion/rfc6035-2otel tracker legacy {{ quote(id) }}
