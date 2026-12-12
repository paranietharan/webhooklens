"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { API_BASE_URL, api } from "@/lib/api";
import type {
  DeliveryAttempt,
  Endpoint,
  ForwardingTarget,
  ReplayResult,
  SignatureProvider,
  WebhookDelivery,
  WebhookLog,
} from "@/types/api";

type Tab = "inspector" | "forwarding";

function prettyBody(raw?: string): string {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

export default function DashboardPage() {
  const [token, setToken] = useState<string>("");
  const [authMode, setAuthMode] = useState<"login" | "register">("login");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [firstName, setFirstName] = useState("");
  const [lastName, setLastName] = useState("");
  const [authMessage, setAuthMessage] = useState("");

  const [endpoints, setEndpoints] = useState<Endpoint[]>([]);
  const [selectedEndpointId, setSelectedEndpointId] = useState<string>("");
  const [activeTab, setActiveTab] = useState<Tab>("inspector");
  const [error, setError] = useState("");

  // Create endpoint form
  const [showNewEndpoint, setShowNewEndpoint] = useState(false);
  const [newEpName, setNewEpName] = useState("");
  const [newEpSigProvider, setNewEpSigProvider] = useState<SignatureProvider>("none");
  const [newEpSigSecret, setNewEpSigSecret] = useState("");
  const [newEpIdempHeader, setNewEpIdempHeader] = useState("Idempotency-Key");
  const [newEpRateLimit, setNewEpRateLimit] = useState(120);

  // Live inspector state
  const [logs, setLogs] = useState<WebhookLog[]>([]);
  const [selectedLog, setSelectedLog] = useState<WebhookLog | null>(null);
  const [sseStatus, setSseStatus] = useState<"disconnected" | "connecting" | "connected">("disconnected");
  const [searchQuery, setSearchQuery] = useState("");
  const [methodFilter, setMethodFilter] = useState("ALL");
  const [nextCursor, setNextCursor] = useState<string | undefined>();

  // Replay state
  const [replayUrl, setReplayUrl] = useState("");
  const [replaying, setReplaying] = useState(false);
  const [replayResult, setReplayResult] = useState<ReplayResult | null>(null);

  // Forwarding & DLQ state
  const [targets, setTargets] = useState<ForwardingTarget[]>([]);
  const [deliveries, setDeliveries] = useState<WebhookDelivery[]>([]);
  const [attemptsByDelivery, setAttemptsByDelivery] = useState<Record<string, DeliveryAttempt[]>>({});
  const [newTargetName, setNewTargetName] = useState("");
  const [newTargetUrl, setNewTargetUrl] = useState("");

  useEffect(() => {
    const saved = window.localStorage.getItem("webhooklens_token");
    if (saved) setToken(saved);
  }, []);

  const loadEndpoints = useCallback(async () => {
    if (!token) return;
    try {
      const list = await api.listEndpoints(token);
      setEndpoints(list);
      if (list.length > 0 && !selectedEndpointId) {
        setSelectedEndpointId(list[0].id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load endpoints");
    }
  }, [token, selectedEndpointId]);

  useEffect(() => {
    loadEndpoints();
  }, [loadEndpoints]);

  const loadLogs = useCallback(
    async (cursor?: string) => {
      if (!token || !selectedEndpointId) return;
      try {
        const res = await api.listLogs(token, selectedEndpointId, 50, cursor);
        setLogs((prev) => (cursor ? [...prev, ...res.data] : res.data));
        setNextCursor(res.pagination.next_cursor);
        if (!cursor && res.data.length > 0) {
          setSelectedLog(res.data[0]);
        }
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to load logs");
      }
    },
    [token, selectedEndpointId]
  );

  const loadForwarding = useCallback(async () => {
    if (!token || !selectedEndpointId) return;
    try {
      const [t, d] = await Promise.all([
        api.listTargets(token, selectedEndpointId),
        api.listDeliveries(token, selectedEndpointId),
      ]);
      setTargets(t);
      setDeliveries(d);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load forwarding data");
    }
  }, [token, selectedEndpointId]);

  useEffect(() => {
    setSelectedLog(null);
    setReplayResult(null);
    loadLogs();
    loadForwarding();
  }, [loadLogs, loadForwarding]);

  // Connect to live SSE stream via single-use ticket (never exposes JWT in URL)
  useEffect(() => {
    if (!token || !selectedEndpointId) return;
    let source: EventSource | null = null;
    let cancelled = false;

    async function connect() {
      setSseStatus("connecting");
      try {
        const { ticket } = await api.createStreamTicket(token, selectedEndpointId);
        if (cancelled) return;
        const url = `${API_BASE_URL}/api/endpoints/${selectedEndpointId}/stream?ticket=${encodeURIComponent(ticket)}`;
        source = new EventSource(url);
        source.addEventListener("connected", () => setSseStatus("connected"));
        source.addEventListener("webhook", (event) => {
          try {
            const incoming = JSON.parse((event as MessageEvent).data) as WebhookLog;
            setLogs((prev) => [incoming, ...prev]);
          } catch {
            // ignore malformed event
          }
        });
        source.onerror = () => setSseStatus("disconnected");
      } catch {
        setSseStatus("disconnected");
      }
    }

    connect();
    return () => {
      cancelled = true;
      source?.close();
      setSseStatus("disconnected");
    };
  }, [token, selectedEndpointId]);

  const selectedEndpoint = useMemo(
    () => endpoints.find((ep) => ep.id === selectedEndpointId),
    [endpoints, selectedEndpointId]
  );

  const filteredLogs = useMemo(() => {
    return logs.filter((l) => {
      if (methodFilter !== "ALL" && l.method !== methodFilter) return false;
      if (!searchQuery.trim()) return true;
      const q = searchQuery.toLowerCase();
      return (
        l.method.toLowerCase().includes(q) ||
        (l.body || "").toLowerCase().includes(q) ||
        l.signature_status.toLowerCase().includes(q) ||
        (l.idempotency_key || "").toLowerCase().includes(q)
      );
    });
  }, [logs, methodFilter, searchQuery]);

  async function handleAuth(e: React.FormEvent) {
    e.preventDefault();
    setAuthMessage("");
    setError("");
    try {
      if (authMode === "login") {
        const res = await api.login(email, password);
        window.localStorage.setItem("webhooklens_token", res.token);
        setToken(res.token);
      } else {
        const res = await api.register(firstName, lastName, email, password);
        setAuthMessage(res.message || "Registered! Check Mailpit to verify your email.");
        setAuthMode("login");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Authentication failed");
    }
  }

  async function handleCreateEndpoint(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    try {
      const created = await api.createEndpoint(token, {
        name: newEpName,
        signature_provider: newEpSigProvider,
        signature_secret: newEpSigSecret || undefined,
        idempotency_header: newEpIdempHeader || undefined,
        rate_limit_rpm: newEpRateLimit,
      });
      setEndpoints((prev) => [created, ...prev]);
      setSelectedEndpointId(created.id);
      setNewEpName("");
      setNewEpSigSecret("");
      setShowNewEndpoint(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create endpoint");
    }
  }

  async function handleReplay() {
    if (!selectedLog || !replayUrl.trim()) return;
    setReplaying(true);
    setReplayResult(null);
    setError("");
    try {
      const res = await api.replayLog(token, selectedEndpointId, selectedLog.id, replayUrl);
      setReplayResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Replay failed");
    } finally {
      setReplaying(false);
    }
  }

  async function handleCreateTarget(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    try {
      const target = await api.createTarget(token, selectedEndpointId, {
        name: newTargetName,
        target_url: newTargetUrl,
      });
      setTargets((prev) => [target, ...prev]);
      setNewTargetName("");
      setNewTargetUrl("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to add target");
    }
  }

  async function handleLoadAttempts(deliveryId: string) {
    try {
      const attempts = await api.listDeliveryAttempts(token, selectedEndpointId, deliveryId);
      setAttemptsByDelivery((prev) => ({ ...prev, [deliveryId]: attempts }));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load attempts");
    }
  }

  async function handleRetryDLQ(deliveryId: string) {
    try {
      const updated = await api.retryDeadLetter(token, selectedEndpointId, deliveryId);
      setDeliveries((prev) => prev.map((d) => (d.id === deliveryId ? updated : d)));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to retry delivery");
    }
  }

  if (!token) {
    return (
      <main className="flex min-h-screen items-center justify-center p-6">
        <div className="w-full max-w-md rounded-xl border border-[#232b3a] bg-[#131822] p-8 shadow-xl">
          <h1 className="text-2xl font-bold tracking-tight">WebHookLens</h1>
          <p className="mt-1 text-sm text-[#8b949e]">
            Real-time webhook inspector, verifier, and reliable forwarding gateway.
          </p>

          {error && (
            <div className="mt-4 rounded-lg border border-red-500/40 bg-red-500/10 p-3 text-sm text-red-300">
              {error}
            </div>
          )}
          {authMessage && (
            <div className="mt-4 rounded-lg border border-emerald-500/40 bg-emerald-500/10 p-3 text-sm text-emerald-300">
              {authMessage}
            </div>
          )}

          <form onSubmit={handleAuth} className="mt-6 space-y-4">
            {authMode === "register" && (
              <div className="grid grid-cols-2 gap-3">
                <input
                  required
                  placeholder="First name"
                  value={firstName}
                  onChange={(e) => setFirstName(e.target.value)}
                  className="rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-2 text-sm"
                />
                <input
                  required
                  placeholder="Last name"
                  value={lastName}
                  onChange={(e) => setLastName(e.target.value)}
                  className="rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-2 text-sm"
                />
              </div>
            )}
            <input
              type="email"
              required
              placeholder="Email address"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              className="w-full rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-2 text-sm"
            />
            <input
              type="password"
              required
              placeholder="Password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-2 text-sm"
            />
            <button
              type="submit"
              className="w-full rounded-lg bg-sky-500 py-2 text-sm font-semibold text-slate-950 hover:bg-sky-400"
            >
              {authMode === "login" ? "Sign in" : "Create account"}
            </button>
          </form>

          <button
            onClick={() => setAuthMode(authMode === "login" ? "register" : "login")}
            className="mt-4 w-full text-center text-xs text-sky-400 hover:underline"
          >
            {authMode === "login"
              ? "Need an account? Register"
              : "Already have an account? Sign in"}
          </button>
        </div>
      </main>
    );
  }

  return (
    <div className="flex min-h-screen">
      {/* Sidebar */}
      <aside className="w-72 border-r border-[#232b3a] bg-[#131822] p-4">
        <div className="flex items-center justify-between">
          <h1 className="text-lg font-bold">WebHookLens</h1>
          <button
            onClick={() => {
              window.localStorage.removeItem("webhooklens_token");
              setToken("");
            }}
            className="text-xs text-[#8b949e] hover:text-white"
          >
            Sign out
          </button>
        </div>

        <button
          onClick={() => setShowNewEndpoint((v) => !v)}
          className="mt-4 w-full rounded-lg bg-sky-500 px-3 py-2 text-sm font-semibold text-slate-950 hover:bg-sky-400"
        >
          + New Endpoint
        </button>

        {showNewEndpoint && (
          <form
            onSubmit={handleCreateEndpoint}
            className="mt-3 space-y-2 rounded-lg border border-[#232b3a] bg-[#0b0e14] p-3 text-xs"
          >
            <input
              required
              placeholder="Endpoint name"
              value={newEpName}
              onChange={(e) => setNewEpName(e.target.value)}
              className="w-full rounded border border-[#232b3a] bg-[#131822] px-2 py-1.5"
            />
            <select
              value={newEpSigProvider}
              onChange={(e) => setNewEpSigProvider(e.target.value as SignatureProvider)}
              className="w-full rounded border border-[#232b3a] bg-[#131822] px-2 py-1.5"
            >
              <option value="none">Signature: None</option>
              <option value="stripe">Signature: Stripe</option>
              <option value="github">Signature: GitHub</option>
              <option value="shopify">Signature: Shopify</option>
              <option value="custom">Signature: Custom HMAC</option>
            </select>
            {newEpSigProvider !== "none" && (
              <input
                placeholder="HMAC Secret"
                value={newEpSigSecret}
                onChange={(e) => setNewEpSigSecret(e.target.value)}
                className="w-full rounded border border-[#232b3a] bg-[#131822] px-2 py-1.5"
              />
            )}
            <input
              placeholder="Idempotency header (optional)"
              value={newEpIdempHeader}
              onChange={(e) => setNewEpIdempHeader(e.target.value)}
              className="w-full rounded border border-[#232b3a] bg-[#131822] px-2 py-1.5"
            />
            <input
              type="number"
              min={1}
              value={newEpRateLimit}
              onChange={(e) => setNewEpRateLimit(Number(e.target.value))}
              className="w-full rounded border border-[#232b3a] bg-[#131822] px-2 py-1.5"
              placeholder="Rate limit (RPM)"
            />
            <button
              type="submit"
              className="w-full rounded bg-emerald-500 py-1.5 font-semibold text-slate-950"
            >
              Create
            </button>
          </form>
        )}

        <div className="mt-4 space-y-1.5">
          {endpoints.map((ep) => (
            <button
              key={ep.id}
              onClick={() => setSelectedEndpointId(ep.id)}
              className={`w-full rounded-lg border px-3 py-2 text-left text-sm transition ${
                ep.id === selectedEndpointId
                  ? "border-sky-500/60 bg-sky-500/10"
                  : "border-transparent hover:bg-white/5"
              }`}
            >
              <div className="flex items-center justify-between">
                <span className="truncate font-medium">{ep.name}</span>
                <span
                  className={`h-2 w-2 rounded-full ${
                    ep.is_active ? "bg-emerald-400" : "bg-amber-400"
                  }`}
                />
              </div>
              <div className="mt-0.5 truncate font-mono text-[11px] text-[#8b949e]">
                /w/{ep.id}
              </div>
            </button>
          ))}
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 p-6">
        {error && (
          <div className="mb-4 rounded-lg border border-red-500/40 bg-red-500/10 p-3 text-sm text-red-300">
            {error}
          </div>
        )}

        {selectedEndpoint ? (
          <>
            <header className="flex flex-wrap items-center justify-between gap-4 border-b border-[#232b3a] pb-4">
              <div>
                <h2 className="text-xl font-bold">{selectedEndpoint.name}</h2>
                <p className="mt-1 font-mono text-xs text-sky-400">
                  {API_BASE_URL}/w/{selectedEndpoint.id}
                </p>
              </div>
              <div className="flex items-center gap-3 text-xs">
                <span
                  className={`rounded-full px-2.5 py-1 font-medium ${
                    sseStatus === "connected"
                      ? "bg-emerald-500/15 text-emerald-300"
                      : "bg-amber-500/15 text-amber-300"
                  }`}
                >
                  SSE: {sseStatus}
                </span>
                <button
                  onClick={() => setActiveTab("inspector")}
                  className={`rounded-lg px-3 py-1.5 font-medium ${
                    activeTab === "inspector" ? "bg-sky-500 text-slate-950" : "bg-[#131822]"
                  }`}
                >
                  Live Inspector
                </button>
                <button
                  onClick={() => setActiveTab("forwarding")}
                  className={`rounded-lg px-3 py-1.5 font-medium ${
                    activeTab === "forwarding" ? "bg-sky-500 text-slate-950" : "bg-[#131822]"
                  }`}
                >
                  Forwarding & DLQ ({deliveries.length})
                </button>
              </div>
            </header>

            {activeTab === "inspector" ? (
              <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-12">
                {/* Event list */}
                <div className="space-y-3 lg:col-span-5">
                  <div className="flex gap-2">
                    <input
                      placeholder="Filter payload, signature, idempotency..."
                      value={searchQuery}
                      onChange={(e) => setSearchQuery(e.target.value)}
                      className="flex-1 rounded-lg border border-[#232b3a] bg-[#131822] px-3 py-1.5 text-sm"
                    />
                    <select
                      value={methodFilter}
                      onChange={(e) => setMethodFilter(e.target.value)}
                      className="rounded-lg border border-[#232b3a] bg-[#131822] px-2 py-1.5 text-sm"
                    >
                      <option value="ALL">ALL</option>
                      <option value="POST">POST</option>
                      <option value="PUT">PUT</option>
                      <option value="PATCH">PATCH</option>
                      <option value="GET">GET</option>
                    </select>
                  </div>

                  <div className="max-h-[70vh] space-y-2 overflow-y-auto pr-1">
                    {filteredLogs.map((item) => (
                      <button
                        key={item.id}
                        onClick={() => {
                          setSelectedLog(item);
                          setReplayResult(null);
                        }}
                        className={`w-full rounded-lg border p-3 text-left text-xs ${
                          selectedLog?.id === item.id
                            ? "border-sky-500 bg-sky-500/10"
                            : "border-[#232b3a] bg-[#131822] hover:border-slate-600"
                        }`}
                      >
                        <div className="flex items-center justify-between">
                          <span className="font-mono font-bold text-sky-400">
                            {item.method}
                          </span>
                          <div className="flex gap-1.5">
                            {item.is_duplicate && (
                              <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] text-amber-300">
                                DUPLICATE
                              </span>
                            )}
                            <span
                              className={`rounded px-1.5 py-0.5 text-[10px] ${
                                item.signature_status === "valid"
                                  ? "bg-emerald-500/20 text-emerald-300"
                                  : item.signature_status === "invalid"
                                  ? "bg-red-500/20 text-red-300"
                                  : "bg-slate-700 text-slate-300"
                              }`}
                            >
                              sig: {item.signature_status}
                            </span>
                          </div>
                        </div>
                        <div className="mt-1 flex justify-between text-[11px] text-[#8b949e]">
                          <span>{item.ip_address}</span>
                          <span>{new Date(item.received_at).toLocaleTimeString()}</span>
                        </div>
                      </button>
                    ))}
                    {nextCursor && (
                      <button
                        onClick={() => loadLogs(nextCursor)}
                        className="w-full rounded-lg border border-[#232b3a] py-2 text-xs text-sky-400 hover:bg-white/5"
                      >
                        Load older events
                      </button>
                    )}
                  </div>
                </div>

                {/* Event detail + Replay */}
                <div className="rounded-xl border border-[#232b3a] bg-[#131822] p-4 lg:col-span-7">
                  {selectedLog ? (
                    <div className="space-y-4">
                      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[#232b3a] pb-3">
                        <div className="font-mono text-sm">
                          <span className="font-bold text-sky-400">{selectedLog.method}</span>{" "}
                          <span className="text-[#8b949e]">{selectedLog.id}</span>
                        </div>
                        {selectedLog.trace_id && (
                          <span className="font-mono text-[11px] text-[#8b949e]">
                            trace: {selectedLog.trace_id}
                          </span>
                        )}
                      </div>

                      {/* One-click Replay */}
                      <div className="rounded-lg border border-[#232b3a] bg-[#0b0e14] p-3">
                        <div className="text-xs font-semibold text-[#8b949e]">
                          One-Click Replay (SSRF-Protected)
                        </div>
                        <div className="mt-2 flex gap-2">
                          <input
                            placeholder="https://example.com/webhooks"
                            value={replayUrl}
                            onChange={(e) => setReplayUrl(e.target.value)}
                            className="flex-1 rounded border border-[#232b3a] bg-[#131822] px-2.5 py-1.5 text-xs"
                          />
                          <button
                            onClick={handleReplay}
                            disabled={replaying || !replayUrl.trim()}
                            className="rounded bg-sky-500 px-3 py-1.5 text-xs font-semibold text-slate-950 disabled:opacity-50"
                          >
                            {replaying ? "Replaying..." : "Replay"}
                          </button>
                        </div>
                        {replayResult && (
                          <div className="mt-2 rounded border border-[#232b3a] bg-[#131822] p-2 text-xs">
                            <div className="flex items-center justify-between">
                              <span
                                className={
                                  replayResult.success ? "text-emerald-400" : "text-red-400"
                                }
                              >
                                {replayResult.error
                                  ? `Error: ${replayResult.error}`
                                  : `HTTP ${replayResult.status_code}`}
                              </span>
                              <span className="text-[#8b949e]">{replayResult.latency_ms}ms</span>
                            </div>
                            {replayResult.response_body && (
                              <pre className="mt-1 max-h-32 overflow-auto font-mono text-[11px] text-slate-300">
                                {replayResult.response_body}
                              </pre>
                            )}
                          </div>
                        )}
                      </div>

                      <div>
                        <h3 className="text-xs font-semibold uppercase text-[#8b949e]">
                          Headers
                        </h3>
                        <pre className="mt-1 max-h-40 overflow-auto rounded-lg bg-[#0b0e14] p-3 font-mono text-xs">
                          {JSON.stringify(selectedLog.headers, null, 2)}
                        </pre>
                      </div>

                      <div>
                        <h3 className="text-xs font-semibold uppercase text-[#8b949e]">
                          Payload Body
                        </h3>
                        <pre className="mt-1 max-h-80 overflow-auto rounded-lg bg-[#0b0e14] p-3 font-mono text-xs">
                          {prettyBody(selectedLog.body) || "(empty body)"}
                        </pre>
                      </div>
                    </div>
                  ) : (
                    <div className="py-20 text-center text-sm text-[#8b949e]">
                      Select a webhook event to inspect headers, payload, and replay.
                    </div>
                  )}
                </div>
              </div>
            ) : (
              /* Forwarding Targets & Deliveries / DLQ */
              <div className="mt-4 space-y-6">
                <section className="rounded-xl border border-[#232b3a] bg-[#131822] p-4">
                  <h3 className="text-sm font-semibold">Forwarding Targets</h3>
                  <form onSubmit={handleCreateTarget} className="mt-3 flex flex-wrap gap-2">
                    <input
                      required
                      placeholder="Target name (e.g. Orders Service)"
                      value={newTargetName}
                      onChange={(e) => setNewTargetName(e.target.value)}
                      className="rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-1.5 text-sm"
                    />
                    <input
                      required
                      placeholder="https://api.example.com/webhooks"
                      value={newTargetUrl}
                      onChange={(e) => setNewTargetUrl(e.target.value)}
                      className="flex-1 rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-1.5 text-sm"
                    />
                    <button
                      type="submit"
                      className="rounded-lg bg-sky-500 px-4 py-1.5 text-sm font-semibold text-slate-950"
                    >
                      Add Target
                    </button>
                  </form>

                  <div className="mt-4 space-y-2">
                    {targets.map((t) => (
                      <div
                        key={t.id}
                        className="flex items-center justify-between rounded-lg border border-[#232b3a] bg-[#0b0e14] px-3 py-2 text-xs"
                      >
                        <div>
                          <div className="font-semibold">{t.name}</div>
                          <div className="font-mono text-[#8b949e]">{t.target_url}</div>
                        </div>
                        <button
                          onClick={async () => {
                            await api.deleteTarget(token, selectedEndpointId, t.id);
                            setTargets((prev) => prev.filter((x) => x.id !== t.id));
                          }}
                          className="text-red-400 hover:underline"
                        >
                          Remove
                        </button>
                      </div>
                    ))}
                  </div>
                </section>

                <section className="rounded-xl border border-[#232b3a] bg-[#131822] p-4">
                  <h3 className="text-sm font-semibold">Deliveries & Dead-Letter Queue</h3>
                  <div className="mt-3 space-y-2">
                    {deliveries.map((d) => (
                      <div
                        key={d.id}
                        className="rounded-lg border border-[#232b3a] bg-[#0b0e14] p-3 text-xs"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="font-mono">{d.target_url}</span>
                          <div className="flex items-center gap-2">
                            <span
                              className={`rounded px-2 py-0.5 font-semibold ${
                                d.status === "delivered"
                                  ? "bg-emerald-500/20 text-emerald-300"
                                  : d.status === "dead_letter"
                                  ? "bg-red-500/20 text-red-300"
                                  : "bg-amber-500/20 text-amber-300"
                              }`}
                            >
                              {d.status} ({d.attempt_count}/{d.max_attempts})
                            </span>
                            <button
                              onClick={() => handleLoadAttempts(d.id)}
                              className="text-sky-400 hover:underline"
                            >
                              Attempts
                            </button>
                            {d.status === "dead_letter" && (
                              <button
                                onClick={() => handleRetryDLQ(d.id)}
                                className="rounded bg-amber-500 px-2 py-0.5 font-semibold text-slate-950"
                              >
                                Retry DLQ
                              </button>
                            )}
                          </div>
                        </div>
                        {d.last_error && (
                          <div className="mt-1 text-red-300">{d.last_error}</div>
                        )}
                        {attemptsByDelivery[d.id] && (
                          <div className="mt-2 space-y-1 border-t border-[#232b3a] pt-2">
                            {attemptsByDelivery[d.id].map((a) => (
                              <div key={a.id} className="flex justify-between text-[11px] text-[#8b949e]">
                                <span>
                                  Attempt #{a.attempt_number}:{" "}
                                  {a.status_code ? `HTTP ${a.status_code}` : a.error_message}
                                </span>
                                <span>{a.latency_ms}ms</span>
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </section>
              </div>
            )}
          </>
        ) : (
          <div className="py-20 text-center text-sm text-[#8b949e]">
            Create your first webhook endpoint from the sidebar to get started.
          </div>
        )}
      </main>
    </div>
  );
}
