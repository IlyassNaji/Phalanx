"use client";

import * as React from "react";
import { useRouter } from "next/navigation";
import { toast } from "sonner";
import { ArrowUpRight, EyeOff, Flag, Loader2, Plus, RefreshCw, Save, Trash2, Upload, Wifi, WifiOff } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import type { CTFState } from "@/lib/types";
import { t } from "@/i18n";

function explain(error: unknown): string {
  return error instanceof Error ? error.message : t("Something went wrong");
}

// Added to a CTF task's goal when stealth mode is on. It is guidance for the
// agents, not an enforced guarantee: the platform does not block noisy tools.
const STEALTH_DIRECTIVE = t(
  "Stealth mode is ON for this engagement. Keep the smallest possible footprint on the target: prefer quiet, low-rate techniques over loud or aggressive scans, avoid writing files or planting artifacts on the target, reuse existing access rather than creating noisy new accounts or sessions, and remove anything you do leave behind before you finish. Treat staying undetected and leaving no traces as part of the objective.",
);

export default function CTFPage() {
  const router = useRouter();
  const fileRef = React.useRef<HTMLInputElement>(null);
  const hydratedRef = React.useRef(false);
  const [state, setState] = React.useState<CTFState | null>(null);
  const [loading, setLoading] = React.useState(true);
  const [busy, setBusy] = React.useState("");
  const [labName, setLabName] = React.useState("");
  const [target, setTarget] = React.useState("");
  const [labNotes, setLabNotes] = React.useState("");
  const [flagTitle, setFlagTitle] = React.useState("");
  const [flagValue, setFlagValue] = React.useState("");
  const [flagNotes, setFlagNotes] = React.useState("");

  const refresh = React.useCallback(async (quiet = false) => {
    try {
      const next = await api.ctf();
      setState(next);
      if (!hydratedRef.current) {
        setLabName(next.lab_name ?? "");
        setTarget(next.target ?? "");
        setLabNotes(next.notes ?? "");
        hydratedRef.current = true;
      }
    } catch (error) {
      if (!quiet) toast.error(explain(error));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => void refresh(true), 2500);
    return () => window.clearInterval(timer);
  }, [refresh]);

  const updateState = (next: CTFState) => {
    setState(next);
    setLabName(next.lab_name ?? "");
    setTarget(next.target ?? "");
    setLabNotes(next.notes ?? "");
  };

  const uploadProfile = async (file?: File) => {
    if (!file) return;
    setBusy("profile");
    try {
      updateState(await api.ctfUploadProfile(file));
      toast.success(t("OpenVPN profile saved privately"));
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
      if (fileRef.current) fileRef.current.value = "";
    }
  };

  const connect = async () => {
    setBusy("vpn");
    try {
      updateState(await api.ctfConnect());
      await refresh(true);
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
    }
  };

  const disconnect = async () => {
    setBusy("vpn");
    try {
      updateState(await api.ctfDisconnect());
      toast.success(t("VPN disconnected"));
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
    }
  };

  const saveLab = async () => {
    setBusy("lab");
    try {
      updateState(await api.ctfUpdateLab({ name: labName, target, notes: labNotes }));
      toast.success(t("Lab details saved"));
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
    }
  };

  const toggleStealth = async (on: boolean) => {
    try {
      updateState(await api.ctfSetStealth(on));
      toast.success(on ? t("Stealth mode on") : t("Stealth mode off"));
    } catch (error) {
      toast.error(explain(error));
    }
  };

  const startTask = async () => {
    const scope = target.trim();
    if (!scope) return;
    setBusy("task");
    try {
      const saved = await api.ctfUpdateLab({ name: labName, target: scope, notes: labNotes });
      updateState(saved);
      let category = (await api.taskCategories()).find((item) => item.name.toLowerCase() === "ctf");
      if (!category) {
        try {
          category = await api.createTaskCategory("CTF");
        } catch {
          category = (await api.taskCategories()).find((item) => item.name.toLowerCase() === "ctf");
        }
      }
      const label = labName.trim() || scope;
      const task = await api.createTask({
        name: `CTF: ${label}`,
        categoryId: category?.id,
        description: `Authorized CTF lab: ${label} (${scope})`,
        goal: [
          `Perform an authorized CTF/lab assessment of ${scope}.`,
          `The approved scope is limited to ${scope}; do not scan, access, or attack other hosts.`,
          "Enumerate the in-scope target, identify and exploit the challenge's intended vulnerabilities, and retrieve its flags.",
          "Use the connected lab VPN for network access. Record evidence, credentials, and each flag found in the task notes.",
          saved.stealth ? STEALTH_DIRECTIVE : "",
          labNotes.trim() ? `Operator notes: ${labNotes.trim()}` : "",
        ].filter(Boolean).join("\n\n"),
        seedFirstIntent: true,
      });
      toast.success(t("CTF task created"));
      router.push(`/function/tasks/detail?id=${encodeURIComponent(task.id)}`);
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
    }
  };

  const addFlag = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setBusy("flag");
    try {
      updateState(await api.ctfAddFlag({ title: flagTitle, value: flagValue, notes: flagNotes, lab_name: labName, target }));
      setFlagTitle("");
      setFlagValue("");
      setFlagNotes("");
      toast.success(t("Flag saved"));
    } catch (error) {
      toast.error(explain(error));
    } finally {
      setBusy("");
    }
  };

  const removeFlag = async (id: string) => {
    try {
      updateState(await api.ctfDeleteFlag(id));
    } catch (error) {
      toast.error(explain(error));
    }
  };

  if (loading && !state) {
    return <div className="flex min-h-64 items-center justify-center"><Loader2 className="size-5 animate-spin text-muted-foreground" /></div>;
  }

  const status = state?.status ?? "disconnected";
  const connected = status === "connected";
  const connecting = status === "connecting";
  const vpnActive = connected || connecting || status === "error";

  return (
    <main className="mx-auto flex w-full max-w-6xl flex-col gap-5 p-4 md:p-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold">{t("CTF Workspace")}</h1>
          <p className="mt-1 text-sm text-muted-foreground">{t("Connect a lab VPN, launch a scoped task, and keep flags with your lab notes.")}</p>
        </div>
        <Button variant="outline" size="sm" onClick={() => void refresh()} disabled={busy !== ""}>
          <RefreshCw className="mr-2 size-4" />{t("Refresh")}
        </Button>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2"><Wifi className="size-4" />{t("Lab VPN")}</CardTitle>
          <CardDescription>{t("Upload an OpenVPN client profile with an inline CA certificate. Scripts, credential prompts, and external profile files are blocked. PHALANX task tools share the tunnel while connected.")}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {!state?.vpn_ready && (
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-sm">
              <p className="font-medium">{t("VPN support needs the CTF runtime")}</p>
              <p className="mt-1 text-muted-foreground">{t("Enable Docker Compose overlay docker-compose.ctf.yml and provide /dev/net/tun on the host, then rebuild PHALANX.")}</p>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <input ref={fileRef} type="file" accept=".ovpn,application/x-openvpn-profile" className="hidden" onChange={(event) => void uploadProfile(event.target.files?.[0])} />
            <Button variant="outline" onClick={() => fileRef.current?.click()} disabled={busy !== "" || vpnActive}>
              {busy === "profile" ? <Loader2 className="mr-2 size-4 animate-spin" /> : <Upload className="mr-2 size-4" />}
              {state?.profile_loaded ? t("Replace profile") : t("Upload .ovpn")}
            </Button>
            <span className="max-w-full truncate text-sm text-muted-foreground">{state?.profile_name ?? t("No profile uploaded")}</span>
            {vpnActive ? (
              <Button variant="destructive" onClick={() => void disconnect()} disabled={busy !== ""}>
                {busy === "vpn" ? <Loader2 className="mr-2 size-4 animate-spin" /> : <WifiOff className="mr-2 size-4" />}{t("Disconnect")}
              </Button>
            ) : (
              <Button onClick={() => void connect()} disabled={busy !== "" || !state?.profile_loaded || connecting}>
                {busy === "vpn" || connecting ? <Loader2 className="mr-2 size-4 animate-spin" /> : <Wifi className="mr-2 size-4" />}{connecting ? t("Connecting") : t("Connect")}
              </Button>
            )}
            <span className={`rounded-full px-2.5 py-1 text-xs font-medium ${connected ? "bg-emerald-500/10 text-emerald-600" : status === "error" ? "bg-destructive/10 text-destructive" : "bg-muted text-muted-foreground"}`}>
              {t(status === "connected" ? "Connected" : status === "connecting" ? "Connecting" : status === "error" ? "VPN error" : "Disconnected")}
            </span>
          </div>
          {state?.message && <p className={`text-sm ${status === "error" ? "text-destructive" : "text-muted-foreground"}`}>{state.message}</p>}
        </CardContent>
      </Card>

      <div className="grid gap-5 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>{t("Lab details")}</CardTitle>
            <CardDescription>{t("Keep the target and engagement notes together. Start a task only after the VPN is connected.")}</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <Input value={labName} onChange={(event) => setLabName(event.target.value)} placeholder={t("Lab name (e.g. HTB Autopilot)")} maxLength={120} />
            <Input value={target} onChange={(event) => setTarget(event.target.value)} placeholder={t("Target IP, CIDR, or fully qualified hostname")} maxLength={255} />
            <Textarea value={labNotes} onChange={(event) => setLabNotes(event.target.value)} placeholder={t("Optional operator notes")} maxLength={4096} />
            <div className="flex items-start justify-between gap-3 rounded-lg border p-3">
              <div className="space-y-0.5">
                <Label htmlFor="ctf-stealth" className="flex items-center gap-2 font-medium text-sm">
                  <EyeOff className="size-4" /> {t("Stealth mode")}
                </Label>
                <p className="text-muted-foreground text-xs">
                  {t("Ask the agents to keep a low profile and leave no traces. Added to new CTF tasks as guidance; it is not enforced.")}
                </p>
              </div>
              <Switch id="ctf-stealth" checked={state?.stealth ?? false} onCheckedChange={(on) => void toggleStealth(on)} />
            </div>
            <div className="flex flex-wrap gap-2">
              <Button variant="outline" onClick={() => void saveLab()} disabled={busy !== ""}>
                {busy === "lab" ? <Loader2 className="mr-2 size-4 animate-spin" /> : <Save className="mr-2 size-4" />}{t("Save lab")}
              </Button>
              <Button onClick={() => void startTask()} disabled={busy !== "" || !connected || !target.trim()}>
                {busy === "task" ? <Loader2 className="mr-2 size-4 animate-spin" /> : <ArrowUpRight className="mr-2 size-4" />}{t("Start CTF task")}
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2"><Flag className="size-4" />{t("Flags")} <span className="text-sm font-normal text-muted-foreground">{state?.flags?.length ?? 0}</span></CardTitle>
            <CardDescription>{t("Save flags found by a task or during your own investigation.")}</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <form className="flex flex-col gap-2" onSubmit={(event) => void addFlag(event)}>
              <div className="grid gap-2 sm:grid-cols-2">
                <Input value={flagTitle} onChange={(event) => setFlagTitle(event.target.value)} placeholder={t("Flag name (optional)")} maxLength={120} />
                <Input value={flagValue} onChange={(event) => setFlagValue(event.target.value)} placeholder={t("Flag value")} maxLength={4096} required />
              </div>
              <div className="flex gap-2">
                <Input value={flagNotes} onChange={(event) => setFlagNotes(event.target.value)} placeholder={t("Notes (optional)")} maxLength={4096} />
                <Button type="submit" disabled={busy !== "" || !flagValue.trim()}>
                  {busy === "flag" ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />}<span className="sr-only">{t("Save flag")}</span>
                </Button>
              </div>
            </form>
            {(state?.flags?.length ?? 0) === 0 ? (
              <div className="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground">{t("No flags saved yet")}</div>
            ) : (
              <ul className="divide-y rounded-lg border">
                {state?.flags.map((flag) => (
                  <li key={flag.id} className="flex items-start justify-between gap-3 p-3">
                    <div className="min-w-0">
                      <div className="font-medium">{flag.title}</div>
                      {(flag.lab_name || flag.target) && <div className="mt-0.5 text-xs text-muted-foreground">{[flag.lab_name, flag.target].filter(Boolean).join(" · ")}</div>}
                      <code className="mt-1 block break-all text-xs text-muted-foreground">{flag.value}</code>
                      {flag.notes && <p className="mt-1 whitespace-pre-wrap text-xs text-muted-foreground">{flag.notes}</p>}
                      <time className="mt-2 block text-xs text-muted-foreground">{new Date(flag.found_at).toLocaleString()}</time>
                    </div>
                    <Button variant="ghost" size="icon" className="size-8 shrink-0" title={t("Delete flag")} onClick={() => void removeFlag(flag.id)}>
                      <Trash2 className="size-4" /><span className="sr-only">{t("Delete flag")}</span>
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>
      </div>
    </main>
  );
}
