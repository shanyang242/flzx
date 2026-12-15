# FLZX HTTP handlers

The admin API uses Go 1.25, net/http and GORM through the Repository layer.

## Where to look

| File | Responsibility |
|------|----------------|
| `handler.go` | Handler setup, route registration, login/captcha and `/flow/test` healthcheck |
| `users.go`, `user_tunnel.go` | Users, quotas and tunnel grants |
| `node_mutations.go` | Server CRUD, installation commands and agent uninstall |
| `tunnel_mutations.go`, `tunnel_delete_resolution.go` | Port-forwarding tunnel CRUD, batch operations and deletion with existing forwards |
| `tunnel_state.go` | Tunnel entry validation |
| `forward_mutations.go`, `forward_services.go`, `forward_cleanup.go` | Forward CRUD, pure `realm` deployment and pending cleanup retries |
| `control_plane.go` | Record lookups, access checks and node commands |
| `diagnosis.go`, `diagnosis_stream.go` | Forward/tunnel diagnosis |
| `flow_upload_batch.go`, `flow_upload_enforcement.go`, `statistics_flow.go` | Traffic billing, quota enforcement and charts |
| `config_access.go` | Configuration visibility and updates |
| `jobs.go`, `upgrade.go` | Scheduled work, node reconnect reconciliation and release download configuration |
| `realm.go`, `kernel.go`, `nftables_traffic.go` | `realm` rendering, agent kernel polling and `nftables` traffic accounting |

## Conventions

- Use raw JWT in Authorization, without a Bearer prefix.
- Keep handlers scoped to their domain; register API routes in `Handler.Register` in `handler.go`.
- Use `h.repo` methods for database access; handlers must not call `repo.DB()` directly.
- Preserve ordinary-user ownership and quota checks on all forward operations.
- The registered routes are the API contract; agent compatibility code does not imply an exposed panel feature.

## Checks

Run from `go-backend`: `go test ./internal/http/handler/...`.
