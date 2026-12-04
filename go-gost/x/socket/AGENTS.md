# FLZX agent panel integration

This package connects the GOST agent to the panel over WebSocket and reports traffic over HTTP.

## Where to look

| File | Responsibility |
|------|----------------|
| `websocket_reporter.go` | Connection lifecycle, encrypted commands, telemetry, diagnosis and agent update support |
| `service.go` | GOST service operations |
| `container.go` | Container detection and lifecycle behavior |
| `uninstall.go` | Scoped cleanup of the installed agent and its resources |
| `tuning*.go`, `tcpfit/` | Network tuning, measurement and restoration |
| `traceroute.go` | Trace probes |

## Conventions

- Inherit `go-gost/x/AGENTS.md`; do not edit generated protobuf files.
- Keep node-secret encryption and command/result contracts consistent with the backend.
- Retain installed tuning filenames and service names so rollback and uninstall find existing resources.
- Agent capabilities are not necessarily exposed by the current FLZX panel routes.

## Checks

Run from `go-gost/x`: `go test ./socket/...`.
