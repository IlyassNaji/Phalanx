"use client";

import * as React from "react";

import { Copy, Inbox, Loader2, RefreshCw, Save, Server, Trash2 } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import type { MailboxConfig, MailboxMessage, MailboxMessageDetail } from "@/lib/types";

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : t("Something went wrong");
}

function messageDate(value: string): string {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : date.toLocaleString(intlLocale);
}

export default function MailboxPage() {
  const [config, setConfig] = React.useState<MailboxConfig | null>(null);
  const [host, setHost] = React.useState("");
  const [port, setPort] = React.useState("993");
  const [username, setUsername] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [query, setQuery] = React.useState("");
  const [messages, setMessages] = React.useState<MailboxMessage[]>([]);
  const [selected, setSelected] = React.useState<MailboxMessageDetail | null>(null);
  const [busy, setBusy] = React.useState("");
  const [loaded, setLoaded] = React.useState(false);
  const [searched, setSearched] = React.useState(false);

  React.useEffect(() => {
    api
      .mailboxConfig()
      .then((next) => {
        setConfig(next);
        setHost(next.host ?? "");
        setPort(String(next.port || 993));
        setUsername(next.username ?? "");
      })
      .catch((error) => toast.error(errorText(error)))
      .finally(() => setLoaded(true));
  }, []);

  async function save(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setBusy("save");
    try {
      const next = await api.mailboxSave({
        host: host.trim(),
        port: Number(port),
        username: username.trim(),
        password,
      });
      setConfig(next);
      setPassword("");
      setMessages([]);
      setSelected(null);
      setSearched(false);
      toast.success(t("Mailbox settings saved"));
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function test() {
    setBusy("test");
    try {
      const result = await api.mailboxTest();
      toast.success(t("Connected to INBOX ({count} messages)", { count: result.messages }));
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function remove() {
    if (!window.confirm(t("Remove the saved mailbox connection?"))) return;
    setBusy("remove");
    try {
      await api.mailboxRemove();
      setConfig({ configured: false, host: "", port: 0, username: "", has_password: false });
      setHost("");
      setPort("993");
      setUsername("");
      setPassword("");
      setMessages([]);
      setSelected(null);
      setSearched(false);
      toast.success(t("Mailbox connection removed"));
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function search(event?: React.FormEvent<HTMLFormElement>) {
    event?.preventDefault();
    setBusy("search");
    try {
      setMessages(await api.mailboxMessages(query.trim()));
      setSelected(null);
      setSearched(true);
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function openMessage(uid: number) {
    setBusy(`message-${uid}`);
    try {
      setSelected(await api.mailboxMessage(uid));
    } catch (error) {
      toast.error(errorText(error));
    } finally {
      setBusy("");
    }
  }

  async function copyLink(link: string) {
    try {
      await navigator.clipboard.writeText(link);
      toast.success(t("Link copied"));
    } catch (error) {
      toast.error(errorText(error));
    }
  }

  if (!loaded) {
    return (
      <div className="flex min-h-64 items-center justify-center">
        <Loader2 className="size-5 animate-spin" />
      </div>
    );
  }

  return (
    <div className="space-y-6 p-4 md:p-6">
      <div>
        <h1 className="font-semibold text-2xl">{t("Mailbox")}</h1>
        <p className="text-muted-foreground text-sm">
          {t(
            "Read verification emails from an inbox you control. PHALANX does not send email or open verification links automatically.",
          )}
        </p>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Server className="size-4" />
            {t("IMAP connection")}
          </CardTitle>
          <CardDescription>
            {t(
              "Use an app password if your mail provider requires one. The connection uses TLS and the saved password is encrypted.",
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={save} className="grid gap-4 md:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="imap-host">{t("IMAP host")}</Label>
              <Input
                id="imap-host"
                value={host}
                onChange={(e) => setHost(e.target.value)}
                placeholder="imap.example.com"
                required
                autoComplete="off"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="imap-port">{t("TLS port")}</Label>
              <Input
                id="imap-port"
                type="number"
                min={1}
                max={65535}
                value={port}
                onChange={(e) => setPort(e.target.value)}
                required
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="imap-user">{t("Username or email")}</Label>
              <Input
                id="imap-user"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                required
                autoComplete="username"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="imap-password">
                {config?.has_password ? t("New app password (leave blank to keep saved)") : t("App password")}
              </Label>
              <Input
                id="imap-password"
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required={!config?.has_password}
                autoComplete="new-password"
              />
            </div>
            <div className="flex flex-wrap gap-2 md:col-span-2">
              <Button type="submit" disabled={busy !== ""}>
                <Save className="mr-2 size-4" />
                {t("Save connection")}
              </Button>
              <Button type="button" variant="outline" disabled={!config?.configured || busy !== ""} onClick={test}>
                {t("Test connection")}
              </Button>
              {config?.configured && (
                <Button type="button" variant="ghost" disabled={busy !== ""} onClick={remove}>
                  <Trash2 className="mr-2 size-4" />
                  {t("Remove")}
                </Button>
              )}
            </div>
          </form>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Inbox className="size-4" />
            {t("INBOX")}
          </CardTitle>
          <CardDescription>
            {t("Search messages received in the last 30 days. The most recent 30 matches are shown.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <form onSubmit={search} className="flex flex-wrap gap-2">
            <Input
              className="min-w-48 flex-1"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              maxLength={100}
              placeholder={t("Search sender, subject, or message text")}
            />
            <Button type="submit" variant="outline" disabled={!config?.configured || busy !== ""}>
              <RefreshCw className="mr-2 size-4" />
              {t("Search inbox")}
            </Button>
          </form>
          {!config?.configured && (
            <p className="text-muted-foreground text-sm">{t("Save a mailbox connection to read messages.")}</p>
          )}
          {searched && messages.length === 0 && (
            <p className="text-muted-foreground text-sm">{t("No messages matched.")}</p>
          )}
          <div className="divide-y rounded-md border">
            {messages.map((message) => (
              <button
                key={message.uid}
                type="button"
                className="flex w-full flex-col gap-1 p-3 text-left hover:bg-muted/50"
                onClick={() => void openMessage(message.uid)}
                disabled={busy !== ""}
              >
                <span className="font-medium">{message.subject || t("(No subject)")}</span>
                <span className="text-muted-foreground text-xs">
                  {message.from} · {messageDate(message.date)}
                </span>
              </button>
            ))}
          </div>
          {selected && (
            <div className="space-y-3 rounded-md border p-4">
              <div>
                <h2 className="font-medium">{selected.message.subject || t("(No subject)")}</h2>
                <p className="text-muted-foreground text-xs">
                  {selected.message.from} · {messageDate(selected.message.date)}
                </p>
              </div>
              {selected.truncated && (
                <p className="text-amber-600 text-xs">{t("Message preview is limited to 64 KiB.")}</p>
              )}
              <pre className="max-h-[30rem] overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 text-sm">
                {selected.body_text}
              </pre>
              {selected.links.length > 0 && (
                <div className="space-y-2">
                  <h3 className="font-medium text-sm">{t("Links in this message")}</h3>
                  {selected.links.map((link) => (
                    <div key={link} className="flex items-center gap-2">
                      <code className="min-w-0 flex-1 truncate text-xs" title={link}>
                        {link}
                      </code>
                      <Button size="icon" variant="outline" title={t("Copy link")} onClick={() => void copyLink(link)}>
                        <Copy className="size-4" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
