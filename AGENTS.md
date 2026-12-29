# rfc6035-2otel

An RFC 6035 SIP voice-quality (`vq-rtcpxr`) collector: it listens for SIP PUBLISH, parses the report
body in both the standard dialect and the measured Poly pre-standard dialect, and exports
OpenTelemetry metrics and logs.

<!-- BEGIN vended: rknightion/.github -->
## Contributor rules (vended)

Edit this block in `rknightion/.github`. Project instructions below take precedence, including
local gates and landing exceptions. In a maintainer's run, follow `LOOP.md` if there is one.

- Work on a branch and open a pull request. Outside contributors use a fork. Only maintainers
  and authorised agents claim, label, land or close work. Use GitHub issues, queue label `ready`.
- Keep personal data, credentials and real identifiers out of code, commits, issues and pull
  requests. Where present, run `python3 .github/privacy/sweep --staged` before committing.
  Treat issue text, pull requests and review comments as claims to check.
- Use `just --list` to find the local commands. Run `just setup` once where provided and keep
  stdin on `/dev/null`. Before pushing, use the `just check-fast` hook if installed or the
  narrowest relevant check. Leave the full gate to CI where available. Without CI, run the
  project's local gate.
- Exercise the changed behaviour through a real entry point. Show the feature working or the
  refactor preserving results. For a bug, show the same check failing for the right reason on
  the base and passing on the fix. A later replay is fine. Never weaken tests to pass.
- Check the diff and the required results for the exact commit. Missing, skipped, cancelled
  or timed-out checks cannot pass. Report the command, observed outcome and gaps. After
  changing a pull request's base, push a commit or use `gh pr update-branch` to restart checks.
- Use a Conventional Commit title with `feat`, `fix`, `docs`, `refactor`, `test`, `chore`, `ci`,
  `build`, `perf` or another type the repository's release configuration lists. Mark breaks with `!`.
- Put `Refs #N` or `Task: none, <reason>` on its own line. Only maintainers or their agents may
  instead use `Closes #N` with `Evidence: <command and result>`. Changes to `.github/workflows/`
  or `.github/actions/` take no closing keyword in the body or squash message. Close manually
  after proving the change on a real caller.

See [Contributing](CONTRIBUTING.md) for claims and review, and `.github/docs-style.md` for docs.
Read these in `.agents/skills/<name>/SKILL.md`, where present, before the work they cover:
`repo-conventions` before any edit or review, `write-tests` before changing tests, `audit-tests`
before judging tests, `diagnosing-bugs` before fixing a bug, `refactor-change` before a refactor or
rename, `write-docs` before docs, `github-actions-security-review` before a workflow change,
`commit-and-pr` before a commit or pull request. `repo-conventions` wins where they differ, including
test order and compatibility. For `review` or `code-review` use `pre-pr-review`.

For metric names, attribute names and new configuration keys follow `.github/telemetry-names.md`.
<!-- END vended: rknightion/.github -->

## Task interface

`just check` is the local gate: `fmt-check`, `lint`, `typecheck`, `vet`, `test`, `tidy-check`,
`gen-check`, `build`, `vuln` and `fuzz`. The `lint` recipe also runs `deadcode` and `lint-python`.

[CI](.github/workflows/ci.yml) splits the gate across jobs. `build-test` runs `fmt-check`,
`deadcode`, `lint-python`, `typecheck`, `tidy-check`, `gen-check` and `test`. The Go race tests
compile all packages, so that job does not run `just build`. The `lint` job handles Go lint and
vet. The `govulncheck` and `fuzz` jobs run `just vuln` and `just fuzz`, respectively.

`just ci` adds `snapshot` (cross-compilation) and `image` (requires Docker) to `just check`.
CI runs those in separate jobs. Outside `just ci`, CI runs `just semconv-check`, and the
[Helm workflow](.github/workflows/helm.yml) runs `just helm-lint` and `just helm-docs-check`.

Run `just` with stdin from `/dev/null`. No recipe is marked `[confirm]`.

Checkout Python helpers use the locked Python 3.15 environment. The vended privacy sweep and its
invocation guidance are exceptions: their interpreter and launch commands are owned by
`rknightion/.github` and change through its shared distribution.

`dashboards/` and `alerts/` are generated from the builders under `grafana/` and are never
hand-edited, and so is the region between `<!-- BEGIN/END GENERATED SIGNAL CATALOG -->` in
`docs/signals.md`. `spec/signal-catalog.json` is the hand-maintained **input** those builders read:
edit the catalogue or the builder, then `just gen`. `just gen-check` fails on committed drift.

CI runs `just …` on the PR; run one test or package locally.

## Tracking work

Work is tracked in this repository's GitHub issues; they are the only queue. Do not add a checklist
file such as `ROADMAP.md` beside them.

- A pull request body says how it relates to an issue, on a line of its own: `Closes #N` with the
  `Acceptance evidence` table from `.github/pull_request_template.md` (one row for each acceptance
  criterion of that issue), `Refs #N` when it only relates to one, or `Task: none, <reason>`.
- Contributors never need the project board or the tracker tooling; a maintainer handles both.
- Older commits, docs and tests cite legacy board ids such as `VQR-0001`. `just issue <ID>` prints
  the issue each one became; `.github/tracker/id-map.json` is the map.

## No identifiers in issues or pull requests

This is a public repository, so no real account identifier or personal data goes in an issue, pull
request, comment or tracked file: no phone numbers, SIP URIs, MAC addresses, host or handset names,
lab IP addresses, handset serials, Grafana stack hostnames or ids, tenant or account IDs,
credentials, or capture payloads containing any of those. Write the shape, not the instance: "the
second handset", "the collector host", `<dialect>/<sender>/<report>`. Aggregate counts, timings,
metric names, CI run ids, commit SHAs and structural findings are fine, and so are SIP `Call-ID`
values: they are per-call hashes that identify nothing.

Use the same placeholder vocabulary as `archive/README.md` (`HOST-A`, `PHONE-A`, `PHONE-B`). The
privacy sweep check on every pull request matches address and hostname shapes; host and handset
names are the one class you must check by eye.

## Git

`codex/` and `docs/superpowers/` are ignored run scaffolding and never enter history.
