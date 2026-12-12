package main

import "github.com/spf13/cobra"

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "bloomery",
		Short:         "Orchestrate AI-assisted software delivery under organizational control",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newDevCmd(), newServerCmd(), newMigrateCmd(),
		newApplyCmd(), newGetCmd(), newDeleteCmd(), newPolicyCmd(), newSchemaCmd(), newAuditCmd(), newRunnerTokenCmd(), newRunnersCmd(), newRunnerCmd(), newEventsCmd(), newDemoCmd(), newEgressProxyCmd(),
		newRunCmd(), newInboxCmd(), newEvidenceCmd(), newVerifyCmd(), newPluginCmd(), newSkillCmd(), newCheckRulesCmd(), newHoldoutCmd(), newMCPCmd(), newIdentityCmd(), newKnowledgeCmd(), newLessonCmd(), newScheduleCmd(), newUsersCmd(), newReportCmd(),
		newVersionCmd(), newWhoAmICmd(),
	)
	return root
}
