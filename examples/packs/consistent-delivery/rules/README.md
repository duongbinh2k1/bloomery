# Check rules of the consistent-delivery pack

These files are mounted read-only at
`$BLOOMERY_CHECK_RULES/consistent-delivery` in every task of a project that
uses the pack (ADR 0050). Agents can read them but cannot change them, so
stories built in parallel are held to the same limits.

| File | Check | Suggested command in `Project.spec.verify.commands` |
|---|---|---|
| `jscpd.json` | `duplication`: copy-paste across the code base, at most 3% of lines | `npx --yes jscpd@4 --config $BLOOMERY_CHECK_RULES/consistent-delivery/jscpd.json .` |
| `file-size.sh` | part of `lint`: no source file over 800 lines | `sh $BLOOMERY_CHECK_RULES/consistent-delivery/file-size.sh` |

A repository that already has duplication can gate on new clones only with
jscpd 5: `jscpd --config … --baseline-from-ref origin/main
--fail-on-new-clones 0 .` (the base branch must be fetched in the sandbox).

To change a limit, edit the file, push the directory again with
`bloomery check-rules push`, and apply the pack with the new digest.
