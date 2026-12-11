import { useQuery, useQueryClient } from "@tanstack/react-query";
import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import { api, logout } from "./api";
import { AuthGate, useMe } from "./auth";
import { lazy, Suspense } from "react";
import { CommandPalette, type Command } from "./components/CommandPalette";
import { ThemeSwitch } from "./components/ThemeSwitch";
import { BrandMark, InboxIcon, KeyIcon, MetricsIcon, ResourcesIcon, RunnersIcon, RunsIcon } from "./components/icons";
import { InboxPage } from "./pages/Inbox";
import { RunPage } from "./pages/Run";
import { RunsPage } from "./pages/Runs";

const MetricsPage = lazy(() => import("./pages/Metrics").then((m) => ({ default: m.MetricsPage })));
const ResourcesPage = lazy(() => import("./pages/Resources").then((m) => ({ default: m.ResourcesPage })));
const TokensPage = lazy(() => import("./pages/Tokens").then((m) => ({ default: m.TokensPage })));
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
  const commands: Command[] = [
    { id: "start", label: "Start a run", hint: "pick a workflow and fill its inputs", to: "/runs?start=" },
    { id: "runs", label: "Go to Runs", to: "/runs" },
    { id: "inbox", label: "Go to Inbox", hint: count ? `${count} waiting` : undefined, to: "/inbox" },
    { id: "metrics", label: "Go to Metrics", to: "/metrics" },
    ...(me.orgAdmin ? [{ id: "runners", label: "Go to Runners", to: "/runners" }] : []),
    { id: "resources", label: "Go to Resources", to: "/resources" },
    { id: "tokens", label: "Manage API tokens", hint: "for the CLI and scripts", to: "/tokens" },
  ];
  return (
    <div className="shell">
      <CommandPalette commands={commands} />
      <aside className="rail">
        <a className="brand" href="/runs" aria-label="Bloomery home">
          <BrandMark />
          <span className="brand-name">bloomery</span>
        </a>
        <nav className="nav" aria-label="Main navigation">
          <NavLink to="/runs">
            <RunsIcon /> Runs
          </NavLink>
          <NavLink to="/inbox">
            <InboxIcon /> Inbox
            {count > 0 && (
              <span className="count" aria-label={`${count} waiting`}>
                {count}
              </span>
            )}
          </NavLink>
          <NavLink to="/metrics">
            <MetricsIcon /> Metrics
          </NavLink>
          {me.orgAdmin && (
            <NavLink to="/runners">
              <RunnersIcon /> Runners
            </NavLink>
          )}
          <NavLink to="/resources">
            <ResourcesIcon /> Resources
          </NavLink>
          <NavLink to="/tokens">
            <KeyIcon /> API tokens
          </NavLink>
        </nav>
        <ThemeSwitch />
        <div className="rail-foot">
          <span className="avatar" aria-hidden="true">
            {me.user.slice(0, 2)}
          </span>
          <span className="who">
            <span className="mono">{me.user}</span>
            <small>{me.orgAdmin ? "org-admin" : "member"}</small>
          </span>
          {me.method === "session" && (
            <button className="btn small ghost" onClick={() => void signOut()} style={{ marginLeft: "auto" }}>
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
          <Route path="/tokens" element={<TokensPage />} />
          <Route path="*" element={<Navigate to="/runs" replace />} />
        </Routes>
        </Suspense>
      </main>
    </div>
  );
}
