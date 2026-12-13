package main

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

func newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "skill", Short: "Publish, review and list Agent Skills (ADR 0025)", Args: cobra.NoArgs}
	cmd.AddCommand(newSkillPushCmd(), newSkillApproveCmd(), newSkillListCmd(), newSkillShowCmd())
	return cmd
}

var tierNames = map[int32]string{-1: "unknown", 0: "0 instructions", 1: "1 scripts", 2: "2 network"}

func newSkillPushCmd() *cobra.Command {
	var scope, version string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "push <dir> --scope <scope>",
		Short: "Upload a skill directory and apply its Skill resource",
		Long: `Push packs a directory with a SKILL.md at its root into a canonical
bundle (hidden files skipped, symlinks rejected), uploads it, and applies a
Skill named after the SKILL.md front matter at --scope, pinned to the
bundle's digest. Owners, sharing and lifecycle fields of an existing Skill
are kept. The server refuses bundles that look like they contain secrets
and derives a risk tier: 0 instructions only, 1 ships scripts, 2 reaches
the network or MCP. A new bundle must be approved by an owner other than
the pusher before runs can use it (tier 0 at project scope needs none).`,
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
		spec, err := currentSkill(cmd, c, scope, b.Manifest.Name)
		if err != nil {
			return err
		}
		spec.Digest, spec.Description = pushed.Msg.GetDigest(), b.Manifest.Description
		if version != "" {
			spec.Version = version
		}
		raw, err := json.Marshal(spec)
		if err != nil {
			return fmt.Errorf("encode skill: %w", err)
		}
		obj := api.Object{APIVersion: api.APIVersion, Kind: api.KindSkill,
			Metadata: api.Metadata{Name: b.Manifest.Name, Scope: scope}, Spec: raw}
		res, err := applyOne(cmd, c, obj, dryRun)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s (%d files, risk tier %s)\n", obj.Ref(), opName(res),
			pushed.Msg.GetDigest(), len(b.Files), tierNames[pushed.Msg.GetRiskTier()])
		return err
	}
	return cmd
}

// currentSkill returns the spec of the Skill at scope/name, or an empty one.
func currentSkill(cmd *cobra.Command, c clients, scope, name string) (api.SkillSpec, error) {
	resp, err := c.resources.Get(cmd.Context(), connect.NewRequest(&bloomeryv1.GetRequest{Kind: api.KindSkill, Scope: scope, Name: name}))
	if connect.CodeOf(err) == connect.CodeNotFound {
		return api.SkillSpec{}, nil
	}
	if err != nil {
		return api.SkillSpec{}, rpcError("get skill "+name, err)
	}
	raw, err := resp.Msg.GetResource().GetSpec().MarshalJSON()
	if err != nil {
		return api.SkillSpec{}, fmt.Errorf("encode skill: %w", err)
	}
	var spec api.SkillSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return api.SkillSpec{}, fmt.Errorf("decode skill %s: %w", name, err)
	}
	return spec, nil
}

func newSkillApproveCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "approve <name> --scope <scope>",
		Short: "Approve the current bundle of a Skill",
		Long: `Approve lets runs use the Skill's current bundle. Only an owner listed in
spec.owners (or, with none, someone who may apply resources at the scope)
may approve, and never whoever pushed the bundle or wrote the Skill's
current revision.`,
		Args: cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "org, unit/<path> or project/<name>")
	_ = cmd.MarkFlagRequired("scope")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.ApproveSkill(cmd.Context(), connect.NewRequest(&bloomeryv1.ApproveSkillRequest{Scope: scope, Name: args[0]}))
		if err != nil {
			return rpcError("approve skill "+args[0], err)
		}
		s := resp.Msg.GetSkill()
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Skill %s/%s %s %s by %s\n", s.GetScope(), s.GetName(), s.GetDigest(), s.GetState(), s.GetApprovedBy())
		return err
	}
	return cmd
}

func newSkillListCmd() *cobra.Command {
	var scope string
	cmd := &cobra.Command{
		Use:   "list [--scope <scope>]",
		Short: "List Skills with the review state of their current bundle",
		Args:  cobra.NoArgs,
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "only this scope")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.ListSkills(cmd.Context(), connect.NewRequest(&bloomeryv1.ListSkillsRequest{Scope: scope}))
		if err != nil {
			return rpcError("list skills", err)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SCOPE\tNAME\tVERSION\tTIER\tSTATE\tAUTHOR\tAPPROVED BY\tNOTE")
		for _, s := range resp.Msg.GetSkills() {
			note := s.GetDeprecated()
			if s.GetSunset() != "" {
				note = joinNote(note, "sunset "+s.GetSunset())
			}
			if src := s.GetSource(); src != "" {
				note = joinNote(note, "from "+src) // ADR 0076
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.GetScope(), s.GetName(), s.GetVersion(),
				tierNames[s.GetRiskTier()], s.GetState(), s.GetAuthor(), s.GetApprovedBy(), note)
		}
		return tw.Flush()
	}
	return cmd
}

func newSkillShowCmd() *cobra.Command {
	var scope, file string
	cmd := &cobra.Command{
		Use:   "show <name> --scope <scope> [--file <path>]",
		Short: "List the files of a Skill's current bundle, or print one, to review it",
		Args:  cobra.ExactArgs(1),
	}
	newClients := serverFlag(cmd)
	cmd.Flags().StringVar(&scope, "scope", "", "org, unit/<path> or project/<name>")
	cmd.Flags().StringVar(&file, "file", "", "print this file of the bundle")
	_ = cmd.MarkFlagRequired("scope")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClients()
		if err != nil {
			return err
		}
		resp, err := c.resources.GetSkillBundle(cmd.Context(), connect.NewRequest(&bloomeryv1.GetSkillBundleRequest{Scope: scope, Name: args[0]}))
		if err != nil {
			return rpcError("get skill bundle", err)
		}
		out := cmd.OutOrStdout()
		if file != "" {
			for _, f := range resp.Msg.GetFiles() {
				if f.GetPath() != file {
					continue
				}
				if f.GetBinary() {
					return fmt.Errorf("%s is binary (%d bytes)", file, f.GetSize())
				}
				_, err := fmt.Fprint(out, f.GetText())
				if err == nil && f.GetTruncated() {
					_, err = fmt.Fprintf(cmd.ErrOrStderr(), "\n(cut at %d of %d bytes)\n", len(f.GetText()), f.GetSize())
				}
				return err
			}
			return fmt.Errorf("the bundle has no file %q", file)
		}
		_, _ = fmt.Fprintln(out, resp.Msg.GetDigest())
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "MODE\tSIZE\tRISK\tPATH")
		for _, f := range resp.Msg.GetFiles() {
			risk := ""
			if f.GetRiskTier() > 0 {
				risk = tierNames[f.GetRiskTier()]
			}
			_, _ = fmt.Fprintf(tw, "%04o\t%d\t%s\t%s\n", f.GetMode(), f.GetSize(), risk, f.GetPath())
		}
		return tw.Flush()
	}
	return cmd
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
