"use client";

import * as React from "react";

import { Ban, Lightbulb, MessageSquareText, RefreshCw, StickyNote, Trash2, Wrench } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { DebriefKind, TaskDebrief } from "@/lib/types";

// Fixed render order and per-kind presentation. Keeps the sections stable
// regardless of which kinds happen to be present.
const KINDS: { kind: DebriefKind; label: string; hint: string; icon: React.ElementType; tone: string }[] = [
  { kind: "blocker", label: t("Blocker"), hint: t("What stopped the mission"), icon: Ban, tone: "text-red-500" },
  { kind: "tool_gap", label: t("Missing tool"), hint: t("A tool or capability the agent needed but lacked"), icon: Wrench, tone: "text-amber-500" },
  { kind: "improvement", label: t("Improvement"), hint: t("How a tool or the workflow could be better"), icon: Lightbulb, tone: "text-sky-500" },
  { kind: "note", label: t("Note"), hint: t("Any other reflection"), icon: StickyNote, tone: "text-muted-foreground" },
];

export function DebriefTab({ taskId }: { taskId: string }) {
  const [entries, setEntries] = React.useState<TaskDebrief[]>([]);
  const [loading, setLoading] = React.useState(true);

  const refresh = React.useCallback(
    async (quiet = false) => {
      if (!quiet) setLoading(true);
      try {
        setEntries(await api.taskDebrief(taskId));
      } catch {
        if (!quiet) setEntries([]);
      } finally {
        if (!quiet) setLoading(false);
      }
    },
    [taskId],
  );

  React.useEffect(() => {
    void refresh();
    // New entries land while the task runs; poll gently so they appear.
    const timer = window.setInterval(() => void refresh(true), 5000);
    return () => window.clearInterval(timer);
  }, [refresh]);

  async function remove(id: number) {
    try {
      await api.deleteTaskDebrief(id);
      setEntries((prev) => prev.filter((e) => e.id !== id));
      toast.success(t("Debrief entry removed"));
    } catch {
      toast.error(t("Something went wrong"));
    }
  }

  const byKind = (kind: DebriefKind) => entries.filter((e) => e.kind === kind);

  return (
    <Card>
      <CardHeader className="flex-row items-start justify-between gap-4">
        <div className="space-y-1">
          <CardTitle className="flex items-center gap-2 text-sm">
            <MessageSquareText className="size-4" /> {t("Mission debrief")}
          </CardTitle>
          <p className="max-w-prose text-muted-foreground text-xs">
            {t(
              "The main agent's retrospective on this task, written after reviewing what the workers and other agents did: what blocked the mission, tools the team needed, and what could be better. Written via the record_debrief tool.",
            )}
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void refresh()}>
          <RefreshCw className="size-4" /> {t("Refresh")}
        </Button>
      </CardHeader>
      <CardContent>
        {loading ? (
          <div className="flex items-center justify-center rounded-md border border-dashed py-16 text-muted-foreground text-sm">
            {t("Loading…")}
          </div>
        ) : entries.length === 0 ? (
          <div className="flex flex-col items-center justify-center gap-2 rounded-md border border-dashed py-16 text-muted-foreground text-sm">
            <MessageSquareText className="size-8 opacity-40" />
            {t("No debrief entries yet")}
          </div>
        ) : (
          <div className="flex flex-col gap-6">
            {KINDS.map(({ kind, label, hint, icon: Icon, tone }) => {
              const rows = byKind(kind);
              if (rows.length === 0) return null;
              return (
                <section key={kind} className="space-y-2">
                  <div className="flex items-center gap-2">
                    <Icon className={`size-4 ${tone}`} />
                    <h4 className="font-medium text-sm">{label}</h4>
                    <span className="text-muted-foreground text-xs">({rows.length})</span>
                    <span className="text-muted-foreground text-xs">· {hint}</span>
                  </div>
                  <ul className="space-y-2">
                    {rows.map((e) => (
                      <li key={e.id} className="group rounded-md border bg-muted/20 p-3">
                        <div className="flex items-start justify-between gap-3">
                          <p className="whitespace-pre-wrap break-words text-sm">{e.body}</p>
                          <Button
                            size="icon"
                            variant="ghost"
                            className="size-7 shrink-0 opacity-0 transition-opacity group-hover:opacity-100"
                            onClick={() => void remove(e.id)}
                            aria-label={t("Delete")}
                          >
                            <Trash2 className="size-4" />
                          </Button>
                        </div>
                        <div className="mt-1 flex items-center gap-2 text-muted-foreground text-xs">
                          <time dateTime={e.created_at}>{new Date(e.created_at).toLocaleString()}</time>
                          {e.intent_id > 0 && <span>· {t("intent #{id}", { id: e.intent_id })}</span>}
                        </div>
                      </li>
                    ))}
                  </ul>
                </section>
              );
            })}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
