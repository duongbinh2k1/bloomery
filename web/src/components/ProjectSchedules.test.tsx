import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { ScheduleFireSchema, ScheduleSchema, type Schedule } from "@gen/run_pb";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it } from "vitest";
import { ScheduleTable } from "./ProjectSchedules";

const RUN_ID = "0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
const slot = timestampFromDate(new Date("2026-12-12T09:00:00Z"));

const html = (schedules: Schedule[]) =>
  renderToStaticMarkup(
    <MemoryRouter>
      <ScheduleTable schedules={schedules} />
    </MemoryRouter>,
  );

const schedule = (name: string, last?: MessageInitShape<typeof ScheduleFireSchema>) =>
  create(ScheduleSchema, {
    name,
    workflow: "nightly-deps",
    cron: "0 2 * * *",
    owner: "alice",
    nextSlot: timestampFromDate(new Date("2026-12-13T02:00:00Z")),
    last: last ? create(ScheduleFireSchema, { slot, ...last }) : undefined,
  });

describe("ScheduleTable", () => {
  it("says how to add schedules when a project has none", () => {
    const out = html([]);
    expect(out).not.toContain("<table");
    expect(out).toContain("No schedules");
    expect(out).toContain("spec.schedules");
  });

  it("lists every schedule with its workflow, cron, timezone and owner", () => {
    const out = html([schedule("nightly"), create(ScheduleSchema, { name: "weekly", workflow: "report", cron: "0 9 * * 1", timezone: "Asia/Ho_Chi_Minh", owner: "alice" })]);
    expect(out.match(/<tr>/g)).toHaveLength(3); // head + two rows
    expect(out).toContain("nightly-deps");
    expect(out).toContain("0 2 * * *");
    expect(out).toContain("UTC"); // empty timezone is UTC
    expect(out).toContain("Asia/Ho_Chi_Minh");
    expect(out).toContain('Runs start as <span class="mono">alice</span>'); // once: the project's owner
    expect(out).toContain("Not fired yet");
  });

  it("links a started slot to its run and shows that the run failed", () => {
    const out = html([schedule("nightly", { outcome: "started", runId: RUN_ID, runStatus: "failed" })]);
    expect(out).toContain(`href="/runs/${RUN_ID}"`);
    expect(out).toContain("0193a1b2");
    expect(out).toContain('class="chip bad">failed</span>');
  });

  it("shows a skipped slot with its reason and no run link", () => {
    const out = html([schedule("nightly", { outcome: "skipped", detail: `run ${RUN_ID} of the previous slot is still running` })]);
    expect(out).toContain('class="chip idle">skipped</span>');
    expect(out).toContain("of the previous slot is still running");
    expect(out).not.toContain("href=");
  });

  it("shows a rejected slot with its reason", () => {
    const out = html([schedule("nightly", { outcome: "rejected", detail: "workflow nightly-deps is missing" })]);
    expect(out).toContain('class="chip bad">rejected</span>');
    expect(out).toContain("workflow nightly-deps is missing");
  });
});
