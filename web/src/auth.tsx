import { useMutation, useQuery } from "@tanstack/react-query";
import { createContext, useContext, useState, type FormEvent, type ReactNode } from "react";
import { Wordmark } from "./components/Wordmark";
import { api, authConfig, errorText, isUnauthenticated, tokenLogin } from "./api";

export interface Me {
  user: string;
  method: string;
  orgAdmin: boolean;
  /** Identity provider groups the user is in now (ADR 0043). */
  groups: string[];
}

const MeContext = createContext<Me | null>(null);

export function useMe(): Me {
  const me = useContext(MeContext);
  if (!me) throw new Error("useMe outside AuthGate");
  return me;
}

/** AuthGate shows the sign-in page until WhoAmI succeeds. */
export function AuthGate({ children }: { children: ReactNode }) {
  const who = useQuery({ queryKey: ["whoami"], queryFn: () => api.auth.whoAmI({}), staleTime: 60_000 });
  if (who.isPending) return null;
  if (who.error) {
    if (isUnauthenticated(who.error)) return <Login onDone={() => void who.refetch()} />;
    return (
      <div className="login">
        <div className="error">{errorText(who.error)}</div>
      </div>
    );
  }
  return <MeContext.Provider value={who.data}>{children}</MeContext.Provider>;
}

function Login({ onDone }: { onDone: () => void }) {
  const cfg = useQuery({ queryKey: ["auth-config"], queryFn: authConfig });
  const [token, setToken] = useState("");
  const signIn = useMutation({ mutationFn: tokenLogin, onSuccess: onDone });
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (token.trim()) signIn.mutate(token.trim());
  };
  const next = encodeURIComponent(window.location.pathname + window.location.search);
  return (
    <main className="login">
      <div className="login-card">
        <div>
          <Wordmark height={30} />
          <h1>Sign in</h1>
        </div>
        {cfg.data?.oidc && (
          <a className="btn ember" href={`/auth/login?next=${next}`} style={{ textAlign: "center", textDecoration: "none" }}>
            Continue with your identity provider
          </a>
        )}
        {cfg.data?.oidc && cfg.data?.tokenLogin && <div className="divider">or</div>}
        {cfg.data?.tokenLogin && (
          <form className="stack" onSubmit={submit}>
            <label className="field">
              API token
              <input type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} placeholder="from .bloomery/users.yaml or a personal token" />
            </label>
            {signIn.error && <div className="error">{errorText(signIn.error)}</div>}
            <button className="btn primary" disabled={signIn.isPending || !token.trim()}>
              Sign in
            </button>
          </form>
        )}
        {cfg.data && !cfg.data.oidc && !cfg.data.tokenLogin && (
          <p className="note">This server accepts API tokens only (the CLI). Ask an admin to enable OIDC or token sign-in.</p>
        )}
      </div>
    </main>
  );
}
