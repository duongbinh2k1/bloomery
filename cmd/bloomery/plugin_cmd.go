package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
)

// newPluginCmd packages and checks out-of-process plugins (DESIGN §23.3).
func newPluginCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "plugin", Short: "Package and verify out-of-process plugins (OCI + cosign)"}
	cmd.AddCommand(newPluginPushCmd(), newPluginVerifyCmd())
	return cmd
}

func newPluginPushCmd() *cobra.Command {
	var manifest string
	var binaries []string
	cmd := &cobra.Command{
		Use:   "push oci://REGISTRY/REPOSITORY[:TAG] --manifest plugin.yaml --binary OS/ARCH=PATH...",
		Short: "Push a plugin as an OCI artifact and print its digest",
		Long: "Push plugin.yaml and one binary per platform as an OCI artifact. Sign the printed digest with cosign\n" +
			"(classic signature tag, e.g. cosign sign --key cosign.key REGISTRY/REPOSITORY@DIGEST) and pin it in a\n" +
			"PluginInstall resource or under plugins: in server.yaml / runner.yaml.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(manifest) //nolint:gosec // the packager names the file
			if err != nil {
				return fmt.Errorf("manifest: %w", err)
			}
			m, err := pluginhost.ParseManifest(raw)
			if err != nil {
				return err
			}
			bins := map[string]string{}
			for _, b := range binaries {
				platform, path, ok := strings.Cut(b, "=")
				if !ok || strings.Count(platform, "/") != 1 {
					return fmt.Errorf("--binary %q: want OS/ARCH=PATH", b)
				}
				bins[platform] = path
			}
			digest, err := pluginhost.Push(cmd.Context(), args[0], m, bins)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), digest)
			return err
		},
	}
	cmd.Flags().StringVar(&manifest, "manifest", "plugin.yaml", "plugin manifest (name, interface, version, configSchema)")
	cmd.Flags().StringArrayVar(&binaries, "binary", nil, "OS/ARCH=PATH, once per platform")
	return cmd
}

func newPluginVerifyCmd() *cobra.Command {
	var digest, kind, cacheDir string
	var keys []string
	cmd := &cobra.Command{
		Use:   "verify oci://REGISTRY/REPOSITORY --digest sha256:... --key cosign.pub --interface sandbox",
		Short: "Download a plugin, check its signature and cache its binary as a server or runner would",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			src := pluginhost.Source{Ref: args[0], Digest: digest}
			for _, k := range keys {
				pub, err := pluginhost.LoadPublicKey(k)
				if err != nil {
					return err
				}
				src.Keys = append(src.Keys, pub)
			}
			f, err := pluginhost.Fetch(cmd.Context(), src, kind, cacheDir)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "✓ %s %s (%s) signature verified\n  %s\n", f.Manifest.Name, f.Manifest.Version, f.Manifest.Interface, f.Path)
			return err
		},
	}
	cmd.Flags().StringVar(&digest, "digest", "", "artifact digest to pin (sha256:...)")
	cmd.Flags().StringArrayVar(&keys, "key", nil, "trusted cosign public key (PEM), repeatable")
	cmd.Flags().StringVar(&kind, "interface", "", "interface the plugin must implement: sandbox, harness, scm, signer, gateway")
	cmd.Flags().StringVar(&cacheDir, "cache-dir", ".bloomery/plugins", "where the verified binary is stored")
	_ = cmd.MarkFlagRequired("digest")
	_ = cmd.MarkFlagRequired("key")
	_ = cmd.MarkFlagRequired("interface")
	return cmd
}
