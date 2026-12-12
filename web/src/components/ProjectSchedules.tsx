import { useQuery } from "@tanstack/react-query";
import type { Schedule, ScheduleFire } from "@gen/run_pb";
import { Link } from "react-router-dom";
import { api } from "../api";
import { ago, shortId, until, when } from "../lib/format";
import { Chip, ErrorNote } from "./ui";

const REFRESH_MS = 30_000;

/** A project's schedules (ADR 0036), as `bloomery schedule list` shows them. */
export function ProjectSchedules({ project }: { project: string }) {
  const list = useQuery({
    queryKey: ["schedules", project],
    queryFn: () => api.runs.listSchedules({ project }),
    refetchInterval: REFRESH_MS,
  });
  return (
    <section className="res-schedules" aria-labelledby="schedules-title">
      <div className="res-schedules-head">
        <h3 id="schedules-title">Schedules</h3>
        {list.isSuccess && <small className="note">{list.data.schedules.length}</small>}
      </div>
      <ErrorNote error={list.error} />
      {list.isSuccess && <ScheduleTable schedules={list.data.schedules} />}
    </section>
  );
}

/** ScheduleTable lists schedules with their next slot and latest outcome. */
export function ScheduleTable({ schedules }: { schedules: Schedule[] }) {
  if (schedules.length === 0) {
    return (
      <p className="note">
        No schedules. Add them under <span className="mono">spec.schedules</span> and apply the project.
      </p>
    );
  }
  // Every schedule runs as whoever applied the project's current revision.
  const owners = [...new Set(schedules.map((s) => s.owner))];
  return (
    <>
      <p className="note">
        Runs start as <span className="mono">{owners.join(", ")}</span>, who applied the project.
      </p>
      <div className="res-table">
        <table className="ledger">
          <thead>
            <tr>
              <th scope="col">Schedule</th>
              <th scope="col">Cron</th>
              <th scope="col">Next slot</th>
              <th scope="col">Last slot</th>
            </tr>
          </thead>
          <tbody>
            {schedules.map((s) => (
              <tr key={s.name}>
                <th scope="row">
                  <span className="strong">{s.name}</span>
                  <span className="sub mono" title="Workflow">
                    {s.workflow}
                  </span>
                </th>
                <td>
                  <span className="mono">{s.cron}</span>
                  <span className="sub">{s.timezone || "UTC"}</span>
                </td>
                <td title={when(s.nextSlot)}>{until(s.nextSlot)}</td>
                <td>
                  <LastFire fire={s.last} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

function LastFire({ fire }: { fire?: ScheduleFire }) {
  if (!fire) return <span className="note">Not fired yet</span>;
  return (
    <span className="fire">
      <span className="fire-line">
        <FireChip fire={fire} />
        {fire.runId && (
          <Link className="mono" to={`/runs/${fire.runId}`}>
            {shortId(fire.runId)}
          </Link>
        )}
        <span className="sub" title={when(fire.slot)}>
          {ago(fire.slot)}
        </span>
      </span>
      {fire.detail && <span className="sub fire-detail">{fire.detail}</span>}
    </span>
  );
}

/** A started slot shows its run's status; a skipped or rejected one says so. */
function FireChip({ fire }: { fire: ScheduleFire }) {
  if (fire.outcome === "started") return <Chip status={fire.runStatus || "pending"} text={fire.runStatus ? undefined : "started"} />;
  return <Chip status={fire.outcome} />;
}
