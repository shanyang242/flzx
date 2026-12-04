# FLZX HTTP handlers

The admin API uses Go 1.25, net/http and GORM through the Repository layer.

## Where to look

| File | Responsibility |
|------|----------------|
| `handler.go` | Handler setup, route registration, login/captcha and compatibility traffic endpoint |
| `users.go`, `user_tunnel.go` | Users, quotas and tunnel grants |
| `node_mutations.go` | Server CRUD, installation commands and agent uninstall |
| `tunnel_mutations.go`, `tunnel_delete_resolution.go` | Tunnel CRUD, batch operations and deletion with existing forwards |
| `tunnel_state.go`, `tunnel_runtime.go` | Tunnel validation and agent runtime reconciliation |
| `forward_mutations.go`, `forward_services.go` | Forward CRUD, service deployment and limits |
| `control_plane.go` | Record lookups, access checks and node commands |
| `diagnosis.go`, `diagnosis_stream.go` | Forward/tunnel diagnosis |
| `flow_upload_*.go`, `flow_policy.go`, `statistics_flow.go` | Traffic reports, quotas and charts |
| `speed_limit.go` | Speed limit rules |
| `config_access.go` | Configuration visibility and updates |
| `jobs.go`, `upgrade.go` | Scheduled work, node reconnect reconciliation and release download configuration |
| `realm.go`, `kernel.go`, `nftables_traffic.go` | Agent kernel state and traffic reconciliation |

## Conventions

- Use raw JWT in Authorization, without a Bearer prefix.
- Keep handlers scoped to their domain; register API routes in `Handler.Register` in `handler.go`.
- Use `h.repo` methods for database access; handlers must not call `repo.DB()` directly.
- Preserve ordinary-user ownership and quota checks on all forward operations.
- The registered routes are the API contract; agent compatibility code does not imply an exposed panel feature.

## Checks

Run from `go-backend`: `go test ./internal/http/handler/...`.
