import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, idem } from "../api";
import { useMe } from "../auth";
import { Chip, Empty, ErrorNote, PageHead } from "../components/ui";
import { ago, shortId, toDate, when } from "../lib/format";

const STALE_MS = 2 * 60_000;

export function RunnersPage() {
  const me = useMe();
  const qc = useQueryClient();
  const runners = useQuery({ queryKey: ["runners"], queryFn: () => api.admin.listRunners({}), refetchInterval: 10_000, enabled: me.orgAdmin });
  const revoke = useMutation({
    mutationFn: (runnerId: string) => api.admin.revokeRunner({ runnerId }, idem()),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["runners"] }),
  });
  const [pool, setPool] = useState("default");
  const join = useMutation({ mutationFn: () => api.admin.createJoinToken({ pool }, idem()) });
  if (!me.orgAdmin) return <Empty>Runners are managed by org-admins.</Empty>;
  const list = runners.data?.runners ?? [];
  return (
    <>
      <PageHead eyebrow="Fleet" title="Runners" />
      <ErrorNote error={runners.error ?? revoke.error} />
      {runners.isSuccess && list.length === 0 ? (
        <Empty>No runners have registered yet.</Empty>
      ) : (
        <table className="ledger">
          <thead>
            <tr>
              <th>Name</th>
              <th>Pool</th>
              <th>Status</th>
              <th>Harnesses</th>
              <th>Isolation</th>
              <th>Labels</th>
              <th>Last seen</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {list.map((r) => {
              const seen = toDate(r.lastSeenAt);
              const status = r.revoked ? "revoked" : seen && Date.now() - seen.getTime() < STALE_MS ? "online" : "offline";
              return (
                <tr key={r.id}>
                  <td>
                    {r.name} <span className="note mono">{shortId(r.id)}</span>
                  </td>
                  <td>{r.pool}</td>
                  <td>
                    <Chip status={status === "online" ? "succeeded" : status === "revoked" ? "failed" : "pending"} text={status} />
                  </td>
                  <td className="mono">{r.harnesses.join(", ")}</td>
                  <td>{r.isolation}</td>
                  <td className="mono">{r.labels.join(", ") || "—"}</td>
                  <td title={when(r.lastSeenAt)}>{ago(r.lastSeenAt)}</td>
                  <td>
                    {!r.revoked && (
                      <button
                        className="btn danger small"
                        disabled={revoke.isPending}
                        onClick={() => window.confirm(`Revoke runner ${r.name}? It can no longer lease tasks.`) && revoke.mutate(r.id)}
                      >
                        Revoke
                      </button>
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      <section className="section">
        <h3>
          Add a runner <small>a join token is shown once</small>
        </h3>
        <form
          className="row"
          onSubmit={(e) => {
            e.preventDefault();
            join.mutate();
          }}
        >
          <label className="field">
            Pool
            <input value={pool} onChange={(e) => setPool(e.target.value)} />
          </label>
          <button className="btn" disabled={join.isPending}>
            Create join token
          </button>
        </form>
        <ErrorNote error={join.error} />
        {join.data && (
          <div className="panel sunk stack" style={{ marginTop: "var(--space-3)" }}>
            <code style={{ wordBreak: "break-all" }}>{join.data.token}</code>
            <span className="note">Expires {when(join.data.expiresAt)}. Start a runner with it: bloomery runner --config runner.yaml</span>
          </div>
        )}
      </section>
    </>
  );
}
