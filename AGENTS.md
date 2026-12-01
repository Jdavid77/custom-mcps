# AGENTS.md

Notes for coding agents working in this repo. The [README](README.md) covers what each MCP does and how to run it. This file covers how to change the code.

## Working in this repo

- Commit straight to `main`, except a new MCP, which goes through a pull request. Use [Conventional Commits](https://www.conventionalcommits.org). The scope is the MCP's folder, `mcplog` or left out, e.g. `feat(akeyless): ...`, `fix(mcplog): ...`, `ci: ...`.
- Don't commit or push unless asked. Don't add AI attribution trailers to commits.
- Never read, print or log a secret value. Credentials come from env vars; tools return item names, never values.
- Check go-sdk APIs against the version pinned in `go.mod` (`go doc github.com/modelcontextprotocol/go-sdk/mcp <Symbol>`), don't recall them.
- Before calling work done, run what CI runs:

  ```sh
  golangci-lint run ./...
  go test ./...
  ```

## Layout

- One folder per MCP, all `package main`. `<name>/main.go` registers the tools and starts the server. Logic that deserves tests goes in other files of the same package, like `akeyless/audit.go`.
- `internal/` is only for code more than one MCP uses (today `internal/mcplog`).
- Adding an MCP: open a pull request from a branch, and follow "Adding an MCP" in the README. Without the path filter in `build.yaml`, CI never builds it.

## Server shape

Every MCP serves the same way, so copy an existing `main()`:

- Streamable HTTP, `Stateless: true`, on `:8080/mcp`, with a `ReadHeaderTimeout` on the `http.Server`.
- `mcplog.New(name)` for the MCP's own logger, `mcplog.SDK(name)` for the go-sdk's, and `mcplog.Middleware` on the server. `LOG_LEVEL` sets the level.
- Tools via `mcp.AddTool` with typed input and output structs. Describe each input field in its `jsonschema` tag.
- The tool description is the agent's only manual: say what the tool returns and every rule the server enforces.
- Each env var the MCP reads gets a row in its README env table.

## Destructive tools

The akeyless MCP sets the pattern; keep it for anything that deletes:

- A `find_*` tool returns candidates. A `delete_*` tool takes a list of them.
- The server checks every name again right before deleting it and skips any that is no longer a candidate. Never trust the caller's list.
- Protected paths (`/cert-manager/`, which the NAS uses outside the cluster) are never deleted, whatever the caller sends.
- Put the decision logic behind interfaces (`secretStore`, `referenceSource`) so it can be tested with fakes.

## Code

- Follow [Effective Go](https://go.dev/doc/effective_go) and [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments). `.golangci.yml` enforces `gofmt -s` and revive's checks for them in CI; `golangci-lint fmt` fixes the formatting. The rules below only add what's specific to this repo.
- Wrap errors with context: `fmt.Errorf("list %s: %w", path, err)`. Tool handlers return the error; the SDK reports it to the client.
- Functions that do I/O take `context.Context` first.
- Close response bodies with `defer func() { _ = resp.Body.Close() }()`, which satisfies errcheck.
- Log counts and safe identifiers, not whole tool arguments. `mcplog` deliberately doesn't log arguments.
- Comments explain why, not what.
- Tests are table-driven with `t.Run`, use fakes, and never touch the network.

## Build and release

- One `Dockerfile` for all MCPs, picked with `--build-arg MCP=<name>`: a static `CGO_ENABLED=0 -trimpath` build on `golang:<version>-alpine`, run on `gcr.io/distroless/static-debian12:nonroot`.
- The Go version lives in two places, the `go` directive in `go.mod` and the `golang` image tag in the `Dockerfile`. Keep them the same. Renovate opens a separate PR for each, so merge them together.
- Releases are automatic: a push to `main` builds the changed MCPs and tags images `latest` and `vYYYY.MM.DD.NN`. Don't create git tags.
- In workflows, name every step, pin actions to a commit digest with the version in a comment, and leave a blank line between steps.
