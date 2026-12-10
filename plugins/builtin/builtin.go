// Package builtin links every builtin plugin into a binary. Import it for
// its side effect: each plugin registers itself in init() (DESIGN §23.2).
package builtin

import (
	_ "github.com/duongbinh/bloomery/plugins/action-scm"      // actions: scm.openMergeRequest, scm.comment
	_ "github.com/duongbinh/bloomery/plugins/artifact-fs"     // artifact: fs
	_ "github.com/duongbinh/bloomery/plugins/harness-mock"    // harness: mock
	_ "github.com/duongbinh/bloomery/plugins/sandbox-process" // sandbox: process
	_ "github.com/duongbinh/bloomery/plugins/scm-local"       // scm: local
	_ "github.com/duongbinh/bloomery/plugins/signer-file"     // signer: file
)
