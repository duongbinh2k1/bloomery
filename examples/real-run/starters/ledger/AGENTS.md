# Working on ledger

- Go, standard library plus the modules in go.mod. The Go toolchain and
  the module proxy (`GOPROXY`) are set up in the environment; do not
  change `GOPROXY`, `GOFLAGS` or the `toolchain` line.
- Before you finish, all of these must pass:
  `go vet ./...`, `go test ./...`, `go mod tidy -diff`.
- Format Go code with `gofmt`.
- Keep the command's output unchanged unless the task says otherwise:
  `TestBalancesTable` pins it.
