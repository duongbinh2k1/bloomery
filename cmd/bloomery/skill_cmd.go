package main

import (
	"encoding/json"
	"fmt"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

func newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "skill", Short: "Publish Agent Skills (ADR 0025)", Args: cobra.NoArgs}
	cmd.AddCommand(newSkillPushCmd())
	return cmd
}

func newSkillPushCmd() *cobra.Command {
	var scope, version string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "push <dir> --scope <scope>",
		Short: "Upload a skill directory and apply its Skill resource",
		Long: `Push packs a directory with a SKILL.md at its root into a canonical
bundle (hidden files skipped, symlinks rejected), uploads it, and applies a
Skill named after the SKILL.md front matter at --scope, pinned to the
bundle's digest. Agent profiles in that scope and below can then list the
skill by name; a run freezes the digest it started with.`,
		Args: cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "org, unit/<path> or project/<name>")
	cmd.Flags().StringVar(&version, "version", "", "version label recorded on the Skill (e.g. 1.2.0)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "check the bundle and the Skill without applying it")
	_ = cmd.MarkFlagRequired("scope")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		b, err := skill.FromDir(args[0])
		if err != nil {
			return err
		}
		c, err := newClients()
		if err != nil {
			return err
		}
		pushed, err := c.resources.PushSkillBundle(cmd.Context(), connect.NewRequest(&bloomeryv1.PushSkillBundleRequest{Bundle: b.Tar}))
		if err != nil {
			return rpcError("push skill "+b.Manifest.Name, err)
		}
		spec, err := json.Marshal(api.SkillSpec{Digest: pushed.Msg.GetDigest(), Version: version, Description: b.Manifest.Description})
		if err != nil {
			return fmt.Errorf("encode skill: %w", err)
		}
		obj := api.Object{APIVersion: api.APIVersion, Kind: api.KindSkill,
			Metadata: api.Metadata{Name: b.Manifest.Name, Scope: scope}, Spec: spec}
		res, err := applyOne(cmd, c, obj, dryRun)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s (%d files)\n", obj.Ref(), opName(res), pushed.Msg.GetDigest(), len(b.Files))
		return err
	}
	return cmd
}
