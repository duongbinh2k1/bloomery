import { useQuery, useQueryClient } from "@tanstack/react-query";
import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import { api, logout } from "./api";
import { AuthGate, useMe } from "./auth";
import { lazy, Suspense } from "react";
import { InboxPage } from "./pages/Inbox";
import { RunPage } from "./pages/Run";
import { RunsPage } from "./pages/Runs";

const MetricsPage = lazy(() => import("./pages/Metrics").then((m) => ({ default: m.MetricsPage })));
const ResourcesPage = lazy(() => import("./pages/Resources").then((m) => ({ default: m.ResourcesPage })));
const RunnersPage = lazy(() => import("./pages/Runners").then((m) => ({ default: m.RunnersPage })));

export function App() {
  return (
    <AuthGate>
      <Shell />
    </AuthGate>
  );
}

function Shell() {
  const me = useMe();
  const qc = useQueryClient();
  const inbox = useQuery({ queryKey: ["inbox", ""], queryFn: () => api.inbox.listInbox({}), refetchInterval: 10_000 });
  const count = inbox.data?.items.length ?? 0;
  const signOut = async () => {
    await logout();
    qc.clear();
    window.location.assign("/");
  };
  return (
    <div className="shell">
      <aside className="rail">
        <a className="brand" href="/runs" aria-label="Bloomery home">
          <span className="brand-mark" aria-hidden="true" />
          <span className="brand-name">Bloomery</span>
        </a>
        <nav className="nav" aria-label="Main navigation">
          <NavLink to="/runs">Runs</NavLink>
          <NavLink to="/inbox">
            Inbox {count > 0 && <span className="count" aria-label={`${count} waiting`}>{count}</span>}
          </NavLink>
          <NavLink to="/metrics">Metrics</NavLink>
          {me.orgAdmin && <NavLink to="/runners">Runners</NavLink>}
          <NavLink to="/resources">Resources</NavLink>
        </nav>
        <div className="rail-foot">
          <span>
            <span className="mono">{me.user}</span>
            {me.orgAdmin && <span className="note"> · org-admin</span>}
          </span>
          {me.method === "session" && (
            <button className="btn small ghost" onClick={() => void signOut()} style={{ justifySelf: "start", paddingLeft: 0 }}>
              Sign out
            </button>
          )}
        </div>
      </aside>
      <main className="main">
        <Suspense fallback={null}>
        <Routes>
          <Route path="/" element={<Navigate to="/runs" replace />} />
          <Route path="/runs" element={<RunsPage />} />
          <Route path="/runs/:id" element={<RunPage />} />
          <Route path="/inbox" element={<InboxPage />} />
          <Route path="/metrics" element={<MetricsPage />} />
          <Route path="/runners" element={<RunnersPage />} />
          <Route path="/resources" element={<ResourcesPage />} />
          <Route path="*" element={<Navigate to="/runs" replace />} />
        </Routes>
        </Suspense>
      </main>
    </div>
  );
}
