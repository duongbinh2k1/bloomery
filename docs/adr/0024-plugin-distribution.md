# 0024. Plugin distribution: OCI artifacts signed with cosign

- Status: accepted
- Date: 2026-12-11
- Milestone: M9

## Context

DESIGN §23.3 says external plugins ship as OCI artifacts (a binary per
platform plus `plugin.yaml`), signed with cosign; a `PluginInstall`
resource pins one by digest and the server checks the signature "against
the trust policy" before starting it; runners load plugins the same way.
It does not define the artifact layout, which cosign signature format is
checked, where trust comes from, or how runners (which never read
resources) learn about installs.

## Decision

- **Layout.** One OCI image manifest, `artifactType`
  `application/vnd.bloomery.plugin.v1`. The config blob is `plugin.yaml`
  (`application/vnd.bloomery.plugin.config.v1+yaml`: `name`, `interface`,
  `version`, optional `description` and `configSchema`). Each layer is the
  binary for one platform (`application/vnd.bloomery.plugin.binary.v1`,
  annotation `dev.bloomery.plugin.platform: linux/amd64`). Only the layer
  for the host's platform is downloaded. `bloomery plugin push` builds and
  pushes it and prints the digest.
- **Signatures.** cosign's classic tag-based format with a key: the tag
  `sha256-<hex>.sig` holds simple-signing payloads whose layer annotation
  carries the signature. A plugin is accepted when one payload names the
  pinned digest and its signature verifies with a trusted public key
  (ECDSA P-256, Ed25519 or RSA PKCS#1 v1.5, SHA-256). Keyless signatures
  (Fulcio + Rekor) and cosign's newer bundle/referrers format are not
  checked yet (BACKLOG).
- **Order.** Signature first, then the manifest digest, `plugin.yaml`
  (interface must match the setting that uses it) and the binary digest.
  Nothing is written to disk before the signature checks out. Verified
  binaries are cached by layer digest; the manifest and signature are
  fetched again at every start, so revoking trust in a key takes effect
  on restart. Registry credentials come from the Docker config keychain.
- **Trust.** Trust is configuration on the machine that runs the plugin,
  never data in the database: `pluginTrust.publicKeys` in server.yaml for
  `PluginInstall` resources, `publicKeys` on each OCI entry under
  `plugins:` in server.yaml or runner.yaml. Without server keys,
  `PluginInstall` resources are ignored with a warning, so an org admin
  cannot make the server run unsigned code by applying a resource.
- **PluginInstall.** Read at server start (changes need a restart). Its
  name becomes a plugin name the scm, signer and gateway settings can use;
  `spec.config` is the default configuration and `spec.env` (new,
  additive) names the variables the plugin may read. A name declared both
  in server.yaml and as a `PluginInstall` is an error.
- **Runners** declare their OCI plugins in runner.yaml (`oci`, `digest`,
  `publicKeys`) and cache them under `<cacheDir>/plugins`; they do not read
  `PluginInstall` resources in v0.1.
- `bloomery plugin verify` runs the same check by hand.

## Consequences

- Artifacts signed with `cosign sign --key` in the classic format verify
  without network access to a transparency log.
- Operators must distribute public keys to servers and runners.
- Pushing runner plugin installs from the server, keyless verification and
  the bundle format are follow-ups.
