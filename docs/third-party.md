# Third-party components

medewi itself is under the [Apache License 2.0](../LICENSE). It uses the
components below. All licenses are permissive; none puts a condition on
medewi's own license. The repository holds none of their code: Go modules
are fetched at build time (versions in `go.mod`), and the panel's scripts
are fetched and pinned by `flake.nix`. Whoever distributes a built binary
must ship the license texts (and Prometheus's `NOTICE`) with it; `go-licenses
save ./cmd/...` collects them.

Checked 2026-12-22 against the modules linked into `./cmd/...`
(`go-licenses report ./cmd/...`).

| Component | License | Where |
|---|---|---|
| prometheus/client_golang, client_model, common, procfs | Apache-2.0 | binaries |
| google.golang.org/protobuf, golang.org/x/sys, golang.org/x/text | BSD-3-Clause | binaries |
| google/uuid, munnerz/goautoneg, remyoudompheng/bigfft, spf13/pflag | BSD-3-Clause | binaries |
| modernc.org/sqlite, libc, mathutil, memory | BSD-3-Clause | binaries |
| SQLite (inside modernc.org/sqlite), musl libc (inside modernc.org/libc) | public domain, MIT | binaries |
| beorn7/perks, cespare/xxhash, dustin/go-humanize | MIT | binaries |
| htmx 4.0.2 | 0BSD | panel (fetched) |
| uPlot 1.6.32 | MIT | panel (fetched) |
| kylelemons/godebug | Apache-2.0 | tests only |

`hashicorp/golang-lru` (MPL-2.0) is in the module graph through
`modernc.org/libc`'s code generator and is not linked into any binary.

Re-check after every dependency bump.

## leva!

leva! is not a dependency: medewi speaks its serial protocol and contains
none of its code. The firmware hex file is public domain; its manuals, the
Status Monitor XML and the help text are not, and stay out of the
repository (see CLAUDE.md, "Never commit").
