// Package builtin links every builtin plugin into a binary. Import it for
// its side effect: each plugin registers itself in init() (DESIGN §23.2).
package builtin

import (
	_ "github.com/duongbinh2k1/bloomery/plugins/action-scm"          // actions: scm.openMergeRequest, scm.comment
	_ "github.com/duongbinh2k1/bloomery/plugins/artifact-fs"         // artifact: fs
	_ "github.com/duongbinh2k1/bloomery/plugins/artifact-s3"         // artifact: s3
	_ "github.com/duongbinh2k1/bloomery/plugins/chat-slack"          // chat: slack
	_ "github.com/duongbinh2k1/bloomery/plugins/chat-teams"          // chat: teams
	_ "github.com/duongbinh2k1/bloomery/plugins/data-seed"           // data: none, seed
	_ "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"     // gateway: litellm
	_ "github.com/duongbinh2k1/bloomery/plugins/gateway-passthrough" // gateway: passthrough
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-claudecode"  // harness: claude-code
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-cli"         // harness: cli
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-codex"       // harness: codex
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-mock"        // harness: mock
	_ "github.com/duongbinh2k1/bloomery/plugins/harness-opencode"    // harness: opencode
	_ "github.com/duongbinh2k1/bloomery/plugins/knowledge-files"     // knowledge: files
	_ "github.com/duongbinh2k1/bloomery/plugins/knowledge-git"       // knowledge: git
	_ "github.com/duongbinh2k1/bloomery/plugins/sandbox-docker"      // sandbox: docker
	_ "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"     // sandbox: process
	_ "github.com/duongbinh2k1/bloomery/plugins/scm-bitbucket"       // scm: bitbucket
	_ "github.com/duongbinh2k1/bloomery/plugins/scm-github"          // scm: github
	_ "github.com/duongbinh2k1/bloomery/plugins/scm-gitlab"          // scm: gitlab
	_ "github.com/duongbinh2k1/bloomery/plugins/scm-local"           // scm: local
	_ "github.com/duongbinh2k1/bloomery/plugins/secrets-aws"         // secrets: aws-secretsmanager
	_ "github.com/duongbinh2k1/bloomery/plugins/secrets-file"        // secrets: file
	_ "github.com/duongbinh2k1/bloomery/plugins/secrets-gcp"         // secrets: gcp-secretmanager
	_ "github.com/duongbinh2k1/bloomery/plugins/secrets-vault"       // secrets: vault
	_ "github.com/duongbinh2k1/bloomery/plugins/signer-file"         // signer: file
	_ "github.com/duongbinh2k1/bloomery/plugins/tracker-jira"        // tracker: jira
)
