"use client";

import * as React from "react";
import Link from "next/link";
import { LightbulbIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { Agent, SkillDraft } from "@/lib/types";

// Review queue for skills proposed by agents. The instructions are shown as raw
// text, not rendered Markdown: the operator must see exactly what agents would load.
export function SkillDrafts({ agents, onApproved }: { agents: Agent[]; onApproved: () => void }) {
  const [drafts, setDrafts] = React.useState<SkillDraft[]>([]);
  const load = React.useCallback(() => {
    api.skillDrafts().then(setDrafts).catch(() => {});
  }, []);
  React.useEffect(() => { load(); }, [load]);

  return (
    <Sheet onOpenChange={(open) => { if (open) load(); }}>
      <SheetTrigger asChild>
        <Button size="sm" variant="outline">
          <LightbulbIcon className="size-3.5" />
          {t("Proposed skills")}
          {drafts.length > 0 && <Badge variant="secondary">{drafts.length}</Badge>}
        </Button>
      </SheetTrigger>
      <SheetContent className="w-full gap-0 sm:max-w-2xl">
        <SheetHeader className="border-b">
          <SheetTitle>{t("Proposed skills")}</SheetTitle>
          <SheetDescription>
            {t("Agents propose these from their own work. Nothing is used until you approve it. Skills are shared by all tasks, so check for client data.")}
          </SheetDescription>
        </SheetHeader>
        <div className="flex flex-1 flex-col gap-4 overflow-y-auto p-4">
          {drafts.length === 0 && <p className="text-sm text-muted-foreground">{t("No proposed skills to review")}</p>}
          {drafts.map((d) => (
            <DraftCard key={d.id} draft={d} agents={agents} onDecided={load} onApproved={onApproved} />
          ))}
        </div>
      </SheetContent>
    </Sheet>
  );
}

function DraftCard({ draft, agents, onDecided, onApproved }: {
  draft: SkillDraft;
  agents: Agent[];
  onDecided: () => void;
  onApproved: () => void;
}) {
  const [visibleTo, setVisibleTo] = React.useState(() => agents.filter((a) => a.key === "worker").map((a) => a.id));
  const [note, setNote] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  async function decide(approve: boolean) {
    setBusy(true);
    try {
      if (approve) {
        await api.approveSkillDraft(draft.id, visibleTo);
        toast.success(t("Skill added: {name}", { name: draft.name }));
        onApproved();
      } else {
        await api.rejectSkillDraft(draft.id, note);
        toast.success(t("Proposal rejected"));
      }
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
      onDecided();
    }
  }

  return (
    <section className="space-y-3 rounded-lg border p-3 text-sm">
      <div>
        <h3 className="font-mono font-semibold">{draft.name}</h3>
        <p className="text-muted-foreground">{draft.description}</p>
      </div>
      <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-words rounded bg-muted p-3 font-mono text-xs">{draft.instructions}</pre>
      <p className="text-xs">
        {t("Evidence")}:{" "}
        {draft.finding_id > 0 ? (
          <Link className="underline" href={`/function/findings/detail?id=${draft.finding_id}`}>
            #{draft.finding_id} {draft.finding_name}
          </Link>
        ) : t("the finding was deleted")}
      </p>
      {!draft.can_approve && (
        <p className="text-xs text-amber-600 dark:text-amber-500">{t("Confirm the finding first: a skill needs a confirmed finding behind it.")}</p>
      )}
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        <span className="text-xs text-muted-foreground">{t("Visible to")}</span>
        {agents.map((a) => (
          <label key={a.id} className="flex cursor-pointer items-center gap-1.5 text-xs">
            <Checkbox
              checked={visibleTo.includes(a.id)}
              onCheckedChange={(on) => setVisibleTo((cur) => on ? [...cur, a.id] : cur.filter((id) => id !== a.id))}
            />
            {a.name}
          </label>
        ))}
      </div>
      <div className="flex items-center gap-2">
        <Input className="h-8" placeholder={t("Reason for rejecting (optional)")} value={note} onChange={(e) => setNote(e.target.value)} />
        <Button size="sm" variant="outline" disabled={busy} onClick={() => decide(false)}>{t("Reject")}</Button>
        <Button size="sm" disabled={busy || !draft.can_approve} onClick={() => decide(true)}>{t("Approve")}</Button>
      </div>
    </section>
  );
}
