package harnesscodex

import (
	"fmt"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// keyEnv carries the gateway key to Codex's custom provider (`env_key`):
// it is never written to a file.
const keyEnv = "BLOOMERY_GATEWAY_KEY"

// features are Codex features that reach services other than the model
// (plugin marketplace, ChatGPT apps); the sandbox reaches the gateway only.
var features = []string{"apps", "plugins", "remote_plugin"}

// configTOML renders CODEX_HOME/config.toml for one invocation. It holds no
// secret: the gateway key stays in the environment.
func (h *Harness) configTOML(cfg harness.Config, tp toolPolicy, systemPrompt string) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by Bloomery's codex harness before every run; edits are lost.\n")
	line := func(k, v string) { fmt.Fprintf(&b, "%s = %s\n", k, v) }
	if cfg.GatewayURL != "" {
		line("model_provider", harnesskit.TOMLString("bloomery"))
	}
	if m, ok := h.cfg.Models[cfg.Model]; ok {
		if m.ContextWindow > 0 {
			line("model_context_window", fmt.Sprint(m.ContextWindow))
			// Compact before the window is full, as Codex does for the
			// models it knows.
			line("model_auto_compact_token_limit", fmt.Sprint(m.ContextWindow*9/10))
		}
		if m.ReasoningEffort != "" {
			line("model_reasoning_effort", harnesskit.TOMLString(m.ReasoningEffort))
		}
	}
	if systemPrompt != "" {
		line("developer_instructions", harnesskit.TOMLString(systemPrompt))
	}
	if !tp.webSearch {
		line("web_search", harnesskit.TOMLString("disabled"))
	}
	b.WriteString("\n[analytics]\nenabled = false\n\n[features]\n")
	for _, f := range features {
		line(f, "false")
	}
	if cfg.GatewayURL != "" {
		b.WriteString("\n[model_providers.bloomery]\n")
		line("name", harnesskit.TOMLString("Bloomery gateway"))
		line("base_url", harnesskit.TOMLString(openAIBase(cfg.GatewayURL)))
		line("env_key", harnesskit.TOMLString(keyEnv))
		line("wire_api", harnesskit.TOMLString("responses"))
		// LiteLLM and most gateways close Codex's WebSocket transport, and
		// Codex prints five reconnects before it falls back to HTTPS.
		line("supports_websockets", "false")
	}
	if len(cfg.MCPServers) > 0 {
		mcp, err := harnesskit.CodexMCPTOML(cfg.MCPServers, tp.mcpTools)
		if err != nil {
			return "", err
		}
		b.WriteString("\n" + mcp)
	}
	return b.String(), nil
}

// openAIBase is the gateway's OpenAI-compatible base URL, which ends in
// /v1 (LiteLLM serves /v1/responses).
func openAIBase(u string) string {
	u = strings.TrimRight(u, "/")
	if strings.HasSuffix(u, "/v1") {
		return u
	}
	return u + "/v1"
}
