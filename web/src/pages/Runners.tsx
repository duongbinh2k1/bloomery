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
  const live = list.filter((r) => status(r.revoked, r.lastSeenAt) === "online");
  const pools = new Set(list.filter((r) => !r.revoked).map((r) => r.pool));
  return (
    <>
      <PageHead eyebrow="Organization fleet" title="Runners" />
      <section className="stats" aria-label="Fleet">
        <div className="stat">
          <span className="stat-label">
            <span className="dot ok" aria-hidden="true" />
            Online
          </span>
          <span className="stat-value">
            {live.length} <small className="note">of {list.filter((r) => !r.revoked).length}</small>
          </span>
        </div>
        <div className="stat">
          <span className="stat-label">Pools</span>
          <span className="stat-value">{pools.size}</span>
        </div>
        <div className="stat">
          <span className="stat-label">Container isolation</span>
          <span className="stat-value">
            {live.filter((r) => r.isolation !== "process").length} <small className="note">online</small>
          </span>
        </div>
        <div className="stat">
          <span className="stat-label">
            <span className="dot bad" aria-hidden="true" />
            Revoked
          </span>
          <span className="stat-value">{list.filter((r) => r.revoked).length}</span>
        </div>
      </section>
      <ErrorNote error={runners.error ?? revoke.error} />
      {runners.isSuccess && list.length === 0 ? (
        <Empty>No runners have registered yet. Create a join token below.</Empty>
      ) : (
        <div className="table-wrap">
          <table className="ledger">
            <thead>
              <tr>
                <th scope="col">Runner</th>
                <th scope="col">Status</th>
                <th scope="col">Pool</th>
                <th scope="col">Isolation</th>
                <th scope="col">Harnesses</th>
                <th scope="col">Labels</th>
                <th scope="col">Last seen</th>
                <th scope="col" className="num">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((r) => {
                const st = status(r.revoked, r.lastSeenAt);
                return (
                  <tr key={r.id} className={r.revoked ? "muted" : undefined}>
                    <th scope="row">
                      <span className="strong">{r.name}</span>
                      <span className="sub mono">{shortId(r.id)}</span>
                    </th>
                    <td>
                      <Chip status={st === "online" ? "succeeded" : st === "revoked" ? "failed" : "pending"} text={st} />
                    </td>
                    <td>{r.pool}</td>
                    <td>
                      <span className={`tag${r.isolation === "process" ? " warn" : ""}`} title={r.isolation === "process" ? "No container boundary: for local development" : undefined}>
                        {r.isolation}
                      </span>
                    </td>
                    <td>
                      <span className="tags">
                        {r.harnesses.map((h) => (
                          <span key={h} className="tag">
                            {h}
                          </span>
                        ))}
                      </span>
                    </td>
                    <td className="mono">{r.labels.join(", ") || "—"}</td>
                    <td title={when(r.lastSeenAt)}>{ago(r.lastSeenAt)}</td>
                    <td className="num">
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
        </div>
      )}

      <section className="panel join" aria-labelledby="join-title">
        <div className="stack">
          <h2 id="join-title">Register a runner</h2>
          <p className="note">
            A join token is single-use and shown once. The runner trades it for a credential bound to its own Ed25519 key; the key never leaves the runner host.
          </p>
          <form
            className="row"
            onSubmit={(e) => {
              e.preventDefault();
              join.mutate();
            }}
          >
            <label className="field">
              Pool
              <input value={pool} onChange={(e) => setPool(e.target.value)} required />
            </label>
            <button className="btn" disabled={join.isPending || !pool.trim()}>
              Create join token
            </button>
          </form>
          <ErrorNote error={join.error} />
        </div>
        <div className="join-out">
          <div className="join-out-head">
            <span className="mono">runner.yaml</span>
            {join.data && <span className="warn-text">shown once · expires {when(join.data.expiresAt)}</span>}
          </div>
          <pre className="mono">
            {[
              `server: ${window.location.origin}`,
              `name: my-runner`,
              `joinToken: ${join.data ? join.data.token : "<create a token>"}`,
              `sandbox: {plugin: docker}`,
              `harnesses: [mock]`,
            ].join("\n")}
          </pre>
          <span className="note">
            Then run <span className="mono">bloomery runner --config runner.yaml</span>
          </span>
        </div>
      </section>
    </>
  );
}

function status(revoked: boolean, lastSeen: Parameters<typeof toDate>[0]): "online" | "offline" | "revoked" {
  if (revoked) return "revoked";
  const seen = toDate(lastSeen);
  return seen && Date.now() - seen.getTime() < STALE_MS ? "online" : "offline";
}
