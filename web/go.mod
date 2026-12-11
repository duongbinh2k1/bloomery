// This file keeps node_modules out of the Go module: some npm packages ship
// .go files, and `go build ./...` must not walk into them.
module github.com/duongbinh2k1/bloomery/web-ignore

go 1.25
