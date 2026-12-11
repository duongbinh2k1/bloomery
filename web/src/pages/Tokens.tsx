import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { api, idem } from "../api";
import { useMe } from "../auth";
import { Chip, ErrorNote, PageHead } from "../components/ui";
import { ago, when } from "../lib/format";
import { LIFETIMES, MAX_NAME, sortTokens, tokenState, type TokenState } from "../lib/tokens";

const CHIP: Record<TokenState, [string, string]> = {
  active: ["succeeded", "active"],
  expiring: ["waiting_approval", "expiring soon"],
  expired: ["canceled", "expired"],
  revoked: ["failed", "revoked"],
};

/** Personal API tokens: for the CLI and scripts, scoped to the signed-in user. */
export function TokensPage() {
  const me = useMe();
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["tokens"], queryFn: () => api.auth.listAPITokens({}) });
  const [name, setName] = useState("");
  const [days, setDays] = useState<number>(30);
  const [copied, setCopied] = useState(false);
  const create = useMutation({
    mutationFn: () => api.auth.createAPIToken({ name: name.trim(), ttlDays: days }, idem()),
    onSuccess: () => {
      setName("");
      setCopied(false);
      void qc.invalidateQueries({ queryKey: ["tokens"] });
    },
  });
  const revoke = useMutation({
    mutationFn: (id: string) => api.auth.revokeAPIToken({ id }, idem()),
    onSuccess: (_, id) => {
      if (create.data?.info?.id === id) create.reset();
      void qc.invalidateQueries({ queryKey: ["tokens"] });
    },
  });
  const tokens = sortTokens(list.data?.tokens ?? []);
  const live = tokens.filter((t) => ["active", "expiring"].includes(tokenState(t))).length;
  const secret = create.data?.token;

  const copy = async () => {
    if (!secret) return;
    try {
      await navigator.clipboard.writeText(secret);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  return (
    <>
      <PageHead eyebrow={<>Signed in as <span className="mono">{me.user}</span></>} title="API tokens" />
      <p className="note lede">
        A token acts as you, with your roles, for the CLI and scripts. Only its digest is stored: the secret is shown once, when you create it. Revoke a token as soon as you stop using it.
      </p>

      <section className="panel token-new" aria-labelledby="new-token">
        <h2 id="new-token">New token</h2>
        <form
          className="token-form"
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
        >
          <label className="field grow">
            Name
            <input value={name} onChange={(e) => setName(e.target.value)} maxLength={MAX_NAME} placeholder="laptop CLI, nightly script…" required />
          </label>
          <fieldset className="field">
            <legend>Expires after</legend>
            <div className="segmented" role="group">
              {LIFETIMES.map((d) => (
                <button key={d} type="button" aria-pressed={days === d} onClick={() => setDays(d)}>
                  {d === 365 ? "1 year" : `${d} days`}
                </button>
              ))}
            </div>
          </fieldset>
          <button className="btn primary" disabled={create.isPending || !name.trim()}>
            Create token
          </button>
        </form>
        <ErrorNote error={create.error} />

        {secret && create.data?.info && (
          <div className="secret" role="status">
            <div className="secret-head">
              <strong>{create.data.info.name}</strong>
              <span className="warn-text">Copy it now: it will not be shown again.</span>
            </div>
            <div className="secret-row">
              <code className="mono">{secret}</code>
              <button type="button" className="btn small" onClick={() => void copy()}>
                {copied ? "Copied" : "Copy"}
              </button>
            </div>
            <p className="note">
              Use it with the CLI: <span className="mono">export BLOOMERY_TOKEN=…</span> then <span className="mono">bloomery run list --project …</span>. Expires {when(create.data.info.expiresAt)}.
            </p>
            <button type="button" className="btn ghost small" onClick={() => create.reset()}>
              I have stored it, hide it
            </button>
          </div>
        )}
      </section>

      <div className="panel-head token-list-head">
        <h2>
          Your tokens <span className="note">{live} usable</span>
        </h2>
      </div>
      <ErrorNote error={list.error ?? revoke.error} />
      <div className="table-wrap">
        <table className="ledger">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Status</th>
              <th scope="col">Created</th>
              <th scope="col">Last used</th>
              <th scope="col">Expires</th>
              <th scope="col" className="num">
                <span className="sr-only">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {tokens.map((t) => {
              const st = tokenState(t);
              const usable = st === "active" || st === "expiring";
              return (
                <tr key={t.id} className={usable ? undefined : "muted"}>
                  <th scope="row" className="strong">
                    {t.name}
                  </th>
                  <td>
                    <Chip status={CHIP[st][0]} text={CHIP[st][1]} />
                  </td>
                  <td title={when(t.createdAt)}>{ago(t.createdAt)}</td>
                  <td title={when(t.lastUsedAt)}>{t.lastUsedAt ? ago(t.lastUsedAt) : "never"}</td>
                  <td>{t.revokedAt ? `revoked ${ago(t.revokedAt)}` : when(t.expiresAt)}</td>
                  <td className="num">
                    {usable && (
                      <button
                        className="btn danger small"
                        disabled={revoke.isPending}
                        onClick={() => window.confirm(`Revoke token "${t.name}"? Anything using it stops working at once.`) && revoke.mutate(t.id)}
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
        {list.isSuccess && tokens.length === 0 && <p className="note table-note">No tokens yet. Create one above to use the CLI without a static token.</p>}
      </div>
    </>
  );
}
