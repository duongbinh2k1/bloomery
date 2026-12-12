---
name: reuse-first
description: Reuse the code base's existing pieces before writing new ones, so stories built in parallel stay consistent. Use for any change to application code.
---

# Reuse before you write

Several agents may be working on stories of the same feature at once. Each
of you sees the run branch as it was when your story started: the design
in `docs/design/` and the shared pieces the foundation step built. Keep
the code base looking as if one careful person wrote it.

## Before you write a function, type or file

1. Read the design document for this feature. Its "Shared pieces" section
   lists the interfaces, types and helpers every story must use.
2. Search the repository for code that already does what you need: names,
   then behaviour (`grep` for the key words, the types you handle, the
   error messages you would write). Look in the shared packages first.
3. If something close exists, use it. If it needs a small extension, extend
   it in place and keep its callers working.
4. Only write new code when nothing fits. Put a helper other stories may
   need where the design's shared pieces live, not inside your story's
   files, and say so in your summary.

## While you write

- Follow the patterns of the surrounding code: naming, error handling,
  logging, file layout, test style. Do not bring a new library or style
  for something the project already does one way.
- Do not copy a block of code to change one line; factor out what differs.
- Keep files small and focused; the `lint` check fails files over the
  pack's size limit.
- Do not change the check rules, the lint configuration or protected
  tests to make a check pass. Fix the code.

## Before you finish

- Read your diff as a reviewer would: is anything duplicated, either
  within your change or with code that already existed?
- The `duplication` check reports copy-paste across the code base. When it
  fails, merge the copies instead of renaming them apart.
