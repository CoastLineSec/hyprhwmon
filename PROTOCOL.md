# hyprhwmon wire protocol (v1)

Transport: unix socket at `$XDG_RUNTIME_DIR/hyprhwmon.sock`, newline-delimited JSON.

## Hello

On connect the server sends one line:

```json
{"hyprhwmon":{"version":"0.1.0","protocol":1,"capabilities":["cpu","memory","network","disk","diskmounts","system","hardware","subscribe"]}}
```

## Requests

```json
{"id":1,"method":"getState","params":{}}
```

Responses carry the same `id`: `{"id":1,"result":...}` or `{"id":1,"error":"message"}`.

| Method | Params | Result |
|---|---|---|
| `ping` | — | `"pong"` |
| `getState` | — | latest `State` (samples synchronously if none yet) |
| `hardware` | — | static `HardwareInfo` |
| `acquire` / `release` | — | `"ok"` — this connection wants / stops wanting ticks |
| `setModules` | `{"modules":["cpu","memory",...]}` | `"ok"` — this connection's module set |
| `setGpuIds` | `{"pciIds":["10de:2203"]}` | `"ok"` — GPUs to read temperatures/extras for |
| `setInterval` | `{"ms":3000}` | effective ms (clamped 500–60000) |
| `subscribe` | — | immediately pushes the latest `State`, then one per sampling tick, all tagged with the subscribe request's `id` |
| `gpu`, `sensors`, `smart` | — | on-demand reports (phase 2/4) |

Module tokens: `cpu, memory, network, disk, diskmounts, processes, system, gpu, power`.

## Demand model

The sampler runs the **union** of all acquired connections' module sets at the configured
interval, and idles completely when no connection is acquired. A connection's demand is
auto-released when it disconnects. Rates (`rxRate`, `readRate`, …) are computed server-side
in bytes/second; after an idle gap the first sample is a warm-up (rates and CPU % read 0).

## State schema

See `internal/state/state.go` — stable JSON field names; changes only with a protocol bump.
Notable conventions: memory in KB; `diskmounts` entries carry both human strings
(`size`/`used`/`avail`/`percent`) and numeric bytes (`sizeBytes`/`usedBytes`/`availBytes`/
`total`); `system.boottime` is `"YYYY-MM-DD HH:MM:SS"` local time.
