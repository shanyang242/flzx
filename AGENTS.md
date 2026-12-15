# AGENTS

FLZX — traffic forwarding panel: Go admin API + SQLite + Vite/React UI + Go agent.

## Structure

| Dir | Role | Entry |
|-----|------|-------|
| `go-backend/` | Admin API (GORM + SQLite, net/http) | `cmd/paneld/main.go` |
| `go-gost/` | Forwarding agent (forked GOST) | `main.go` |
| `go-gost/x/` | Protocol handlers/dialers/listeners (own module) | — |
| `vite-frontend/` | React dashboard (shadcn bridge + Tailwind v4) | `src/App.tsx` |
| `doc/` | Current FLZX guides and release changelog (VitePress) | `.vitepress/config.mts` |
| `skills/flzx-api/` | FLZX API operations skill and domain references | `SKILL.md` |

`go-gost/go.mod` uses `replace github.com/go-gost/x => ./x`.

## Commands

```bash
# Backend
(cd go-backend && go run ./cmd/paneld)        # SERVER_ADDR defaults to :6365
(cd go-backend && make build)
(cd go-backend && go test ./...)

# Frontend
(cd vite-frontend && pnpm install)
(cd vite-frontend && pnpm run dev)             # host 0.0.0.0:3000
(cd vite-frontend && pnpm run build)           # tsc && vite build
(cd vite-frontend && pnpm run lint)            # eslint --fix (no typecheck command)

# Agent
(cd go-gost && go run .)

# Docs
(cd doc && npm ci && npm run dev)            # npm run build -> doc/.vitepress/dist
```

## Conventions

- **Auth**: raw JWT in `Authorization` header — **no `Bearer` prefix** (both frontend and backend).
- **API envelope**: all responses `{code, msg, data, ts}` (code 0 = success).
- **Frontend UI**: import from `src/shadcn-bridge/heroui/*`, never `@heroui/*` or `@nextui-org/*`.
- **Identity**: use FLZX everywhere (UI, logs, fixtures, documentation, configuration, env vars, system services, and nftables table `flzx_kernel`). Keep upstream attribution and license files (`README.md`, `NOTICE`, `LICENSE*`), without legacy FLYX/FLVX/flux-panel compatibility shims.
- **Tailwind theme**: `globals.css` must import `tailwind-theme.pcss` or semantic classes break.
- **Backend DB**: handlers use Repository methods, never `repo.DB()` directly.
- **GORM models**: always define `TableName()` (GORM pluralizes by default).
- **GORM tags**: no `type:jsonb` or `type:serial` (SQLite incompatible).
- **Commits**: commit under the git identity of the person you are working for — whoever makes the change is the author. Never set `user.name` / `user.email` to someone else (e.g. the repo owner) and never impersonate another contributor. Don't add AI `Co-Authored-By` trailers (e.g. `Co-Authored-By: Claude …`), and don't use an AI tool's identity as the commit author.
- **Go versions**: `go.mod` says 1.25.0 for all three modules; CI and the Docker images build with Go 1.25.

## Releases

- Before triggering a release (`docker-build.yml`, input `version`), add a `## <version>` section to `doc/changelog.md` (Chinese, user-facing, date line under the heading, a **升级** line when node agents must be upgraded) and merge it: the release notes take that section, falling back to the commit list since the previous tag (`.github/scripts/release-notes.sh`).
- Keep `doc/changelog.md`, `doc/index.md`, and affected pages in `doc/guide/` aligned with current FLZX features. The docs can be built with `(cd doc && npm run build)`; publishing the docs site is a separate action.
- When API behavior changes, update the corresponding `skills/flzx-api/references/` files. Preserve the raw-JWT header, multi-user permissions, request field names, and units.
- Keep demo version strings and fixtures (`vite-frontend/src/demo/`) aligned with changed endpoints or UI fields. CI builds the demo with `VITE_DEMO=true VITE_BASE=/flzx/demo/` and runs `vite-frontend/scripts/demo/check.mjs`.

## Anti-patterns

- `install.sh`: `REPO` defaults to `shanyang242/flzx`. The release job rewrites `REPO`, the version and `PINNED_VERSION` in the release copy, so don't hand-edit those for a release.
- Don't edit `go-gost/x/internal/util/grpc/proto/*.pb.go` (generated).
- Preserve existing tests. No Vitest/Jest runner is configured; `src/pages/forward/import-format.test.ts` uses Node's built-in test API.
- Don't reintroduce `@heroui/*` or `@nextui-org/*` packages.

## Testing

- Backend: `(cd go-backend && go test ./...)` — includes contract tests in `tests/contract/`.
- Frontend: CI runs ESLint, the TypeScript/Vite build and the demo browser check; an import-format test is retained in source.
- CI runs `gofmt -l`, `go vet` and `go test ./...` on `go-backend`, `eslint .` on the frontend, and builds the backend image (amd64, not pushed).

## Build quirks

- `vite-frontend` uses `rolldown-vite` (Rust bundler), not standard Vite.
- `vite.config.ts`: build uses default minify and treeshake, no sourcemaps.
- The backend image is built from the repo root (`docker build -f go-backend/Dockerfile .`, ignore file `go-backend/Dockerfile.dockerignore`). It builds the Go backend with CGO disabled and persists SQLite under `/app/data`.
- SQLite: existing `node` / `tunnel` / `forward` tables are not AutoMigrated; `prepareSQLiteLegacyColumns` adds any model field missing from them.
- The release workflow builds `go-gost` with `CGO_ENABLED=0` then compresses with UPX `--best --lzma`.
- The release also pushes the node agent image `ghcr.io/<owner>/flzx-agent` from `go-gost/docker/` (same UPX binaries). In the container (`FLZX_AGENT_CONTAINER=1`) there is no systemd: upgrade/rollback swap the running agent binary (`/etc/flzx-agent/flzx-agent`) and stop the agent so the restart policy brings it back.
