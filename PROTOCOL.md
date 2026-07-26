# hyprhwmon wire protocol (v2)

Transport: unix socket at `$XDG_RUNTIME_DIR/hyprhwmon.sock`, newline-delimited JSON.

## Hello

On connect the server sends one line:

```json
{"hyprhwmon":{"version":"0.1.0","protocol":2,"capabilities":["cpu","memory","network","disk","diskmounts","processes","system","hardware","gpu","power","sensors","smart","subscribe","proctopn","logging"]}}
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
| `setProcTopN` | `{"n":0}` | effective n for this connection — caps the emitted `processes` list; `0` = all, default 100; the engine runs the most demanding acquired value (0 wins, else the max) |
| `setLogging` | `{"enabled":true}` (param optional) | log status `{enabled, dir, files, totalBytes, everyMs, error?}` — toggles the JSONL recorder ($XDG_STATE_HOME/hyprhwmon/metrics-*.jsonl, ~10s cadence, processes trimmed to 15 with full command lines removed, 50MB files, 200MB dir budget with oldest-first deletion). Files are private to the user. Global daemon state, NOT persisted across restarts — clients re-assert on connect. While enabled the engine keeps sampling a core module set and all detected GPUs even with zero clients. Omit `enabled` for a pure status query. |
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
`total`); `system.boottime` is `"YYYY-MM-DD HH:MM:SS"` local time. Process entries carry
`state` (the /proc stat letter), `threads`, `startedUnix` (boot time + starttime/CLK_TCK),
and exact `startedTicks` alongside the CPU/memory/command/username fields. SMART health is
`null` until supported data has a nonzero update timestamp; `refreshError` reports a failed
explicit refresh without discarding a previously valid reading.
