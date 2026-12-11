// Sign-in with the admin bearer token (admin.token); it is kept in sessionStorage only.
import { useState } from "react";
import { KeyRound } from "lucide-react";
import { Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input } from "@eunomia/ui";
import { adminToken, api } from "@/lib/api";

export function TokenSignIn({ onSignedIn, reason }: { onSignedIn: () => void; reason?: string }) {
  const [token, setToken] = useState("");
  const [error, setError] = useState(reason ?? "");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    adminToken.set(token.trim());
    try {
      await api.info();
      onSignedIn();
    } catch (err) {
      adminToken.clear();
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-screen w-full items-center justify-center bg-surface-0 p-6">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <div className="mb-2 flex h-9 w-9 items-center justify-center rounded-md bg-brand-sky/10 text-brand-sky">
            <KeyRound className="h-4 w-4" />
          </div>
          <CardTitle>Eunomia MCP Console</CardTitle>
          <CardDescription>
            Enter the admin token of this mcp-dsagent (<code>admin.token</code>). It stays in this browser tab.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={submit} className="flex flex-col gap-3">
            <Input
              type="password"
              autoFocus
              autoComplete="off"
              placeholder="Admin token"
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
            {error && <p className="text-xs text-danger-700 dark:text-danger-300">{error}</p>}
            <Button type="submit" disabled={busy || token.trim() === ""}>
              {busy ? "Checking…" : "Sign in"}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
