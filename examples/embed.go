// Package examples embeds the demo assets used by `bloomery demo`.
package examples

import "embed"

// Demo holds demo-repo/ (dotfiles included) and workflows/demo.yaml.
//
//go:embed all:demo-repo workflows/demo.yaml
var Demo embed.FS

// DemoRepoPlaceholder is replaced with the demo repository's path.
const DemoRepoPlaceholder = "__DEMO_REPO__"
