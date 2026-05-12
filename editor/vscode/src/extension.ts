import * as vscode from "vscode";
import { BrowskiClient } from "./client";

interface RegisteredFolder {
    folderUri: string;
    fsPath: string;
    projectId: string;
    sessionId: string;
}

class BrowskiSession {
    private client: BrowskiClient;
    private folders = new Map<string, RegisteredFolder>(); // keyed by folderUri
    private status: vscode.StatusBarItem;
    private connected = false;
    private retryHandle?: NodeJS.Timeout;

    constructor(private context: vscode.ExtensionContext) {
        this.client = new BrowskiClient(this.config().daemonAddress);
        this.status = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
        this.status.command = "browski.openContext";
        context.subscriptions.push(this.status);
        this.refreshStatus();
    }

    async start(): Promise<void> {
        await this.connect();

        // Register every workspace folder currently open.
        for (const f of vscode.workspace.workspaceFolders ?? []) {
            await this.registerFolder(f);
        }

        // Watch for folder add/remove.
        this.context.subscriptions.push(
            vscode.workspace.onDidChangeWorkspaceFolders((e) => {
                e.added.forEach((f) => void this.registerFolder(f));
                e.removed.forEach((f) => void this.unregisterFolder(f));
            })
        );

        // React to settings changes.
        this.context.subscriptions.push(
            vscode.workspace.onDidChangeConfiguration((e) => {
                if (e.affectsConfiguration("browski.daemonAddress")) {
                    this.client.setBase(this.config().daemonAddress);
                    void this.connect();
                }
            })
        );

        // Track active editor changes as light-weight events for richer context.
        this.context.subscriptions.push(
            vscode.window.onDidChangeActiveTextEditor((editor) => {
                if (!editor) {
                    return;
                }
                const folder = this.findFolderFor(editor.document.uri);
                if (folder) {
                    void this.client
                        .recordEvent(folder.fsPath, folder.sessionId, "editor_focus",
                            JSON.stringify({ file: vscode.workspace.asRelativePath(editor.document.uri, false) }))
                        .catch(() => undefined);
                }
            })
        );
    }

    async stop(): Promise<void> {
        if (this.retryHandle) {
            clearTimeout(this.retryHandle);
        }
        if (!this.config().autoEndSessionOnClose) {
            return;
        }
        await Promise.allSettled(
            Array.from(this.folders.values()).map((f) =>
                this.client.endSession(f.sessionId, "vscode workspace closed")
            )
        );
    }

    private async connect(): Promise<void> {
        try {
            await this.client.health();
            this.connected = true;
            if (this.retryHandle) {
                clearTimeout(this.retryHandle);
                this.retryHandle = undefined;
            }
        } catch (err) {
            this.connected = false;
            this.scheduleRetry();
        }
        this.refreshStatus();
    }

    private scheduleRetry(): void {
        if (this.retryHandle) {
            return;
        }
        this.retryHandle = setTimeout(() => {
            this.retryHandle = undefined;
            void this.connect();
        }, 15_000);
    }

    private async registerFolder(folder: vscode.WorkspaceFolder): Promise<void> {
        if (folder.uri.scheme !== "file") {
            return;
        }
        try {
            const resp = await this.client.registerProject(folder.uri.fsPath, this.detectIDE());
            this.folders.set(folder.uri.toString(), {
                folderUri: folder.uri.toString(),
                fsPath: folder.uri.fsPath,
                projectId: resp.project_id,
                sessionId: resp.session_id,
            });
            this.refreshStatus();
        } catch (err) {
            this.connected = false;
            this.scheduleRetry();
            this.refreshStatus();
        }
    }

    private async unregisterFolder(folder: vscode.WorkspaceFolder): Promise<void> {
        const key = folder.uri.toString();
        const reg = this.folders.get(key);
        if (!reg) {
            return;
        }
        this.folders.delete(key);
        if (this.config().autoEndSessionOnClose) {
            await this.client.endSession(reg.sessionId, "workspace folder removed").catch(() => undefined);
        }
        this.refreshStatus();
    }

    private findFolderFor(uri: vscode.Uri): RegisteredFolder | undefined {
        const f = vscode.workspace.getWorkspaceFolder(uri);
        if (!f) {
            return undefined;
        }
        return this.folders.get(f.uri.toString());
    }

    private detectIDE(): string {
        const override = this.config().ide;
        if (override) {
            return override;
        }
        const app = (vscode.env.appName || "").toLowerCase();
        if (app.includes("cursor")) {
            return "cursor";
        }
        if (app.includes("windsurf")) {
            return "windsurf";
        }
        return "vscode";
    }

    private config() {
        const c = vscode.workspace.getConfiguration("browski");
        return {
            daemonAddress: c.get<string>("daemonAddress", "http://127.0.0.1:7878"),
            ide: c.get<string>("ide", ""),
            autoEndSessionOnClose: c.get<boolean>("autoEndSessionOnClose", true),
        };
    }

    private refreshStatus(): void {
        if (!this.connected) {
            this.status.text = "$(circle-slash) Browski";
            this.status.tooltip = "Browski daemon unreachable. Click to retry.";
            this.status.show();
            return;
        }
        const n = this.folders.size;
        this.status.text = `$(database) Browski${n > 0 ? ` · ${n}` : ""}`;
        this.status.tooltip = n > 0
            ? `Browski watching ${n} project${n === 1 ? "" : "s"}. Click to view context.`
            : "Browski connected. No workspace registered.";
        this.status.show();
    }

    // ---- command handlers ----

    async openContext(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        try {
            const text = await this.client.getContext(folder.fsPath, "text") as string;
            const doc = await vscode.workspace.openTextDocument({ language: "markdown", content: text });
            await vscode.window.showTextDocument(doc, { preview: true });
        } catch (err) {
            vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`);
        }
    }

    async copyContext(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        try {
            const text = await this.client.getContext(folder.fsPath, "text") as string;
            await vscode.env.clipboard.writeText(text);
            vscode.window.showInformationMessage("Browski context copied to clipboard.");
        } catch (err) {
            vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`);
        }
    }

    async saveDecision(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        const description = await vscode.window.showInputBox({ prompt: "Decision (one-line description)" });
        if (!description) {
            return;
        }
        const ctx = await vscode.window.showInputBox({ prompt: "Context (optional)" }) ?? "";
        const outcome = await vscode.window.showInputBox({ prompt: "Outcome (optional)" }) ?? "";
        try {
            await this.client.saveDecision(folder.fsPath, description, ctx, outcome);
            vscode.window.showInformationMessage("Browski: decision saved.");
        } catch (err) {
            vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`);
        }
    }

    async markFailedAttempt(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        const note = await vscode.window.showInputBox({ prompt: "What did you try that didn't work?" });
        if (!note) {
            return;
        }
        await this.client
            .recordEvent(folder.fsPath, folder.sessionId, "failed_attempt", note)
            .then(() => vscode.window.showInformationMessage("Browski: failed attempt recorded."))
            .catch((err) => vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`));
    }

    async markHypothesis(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        const note = await vscode.window.showInputBox({ prompt: "What's your hypothesis?" });
        if (!note) {
            return;
        }
        await this.client
            .recordEvent(folder.fsPath, folder.sessionId, "hypothesis", note)
            .then(() => vscode.window.showInformationMessage("Browski: hypothesis recorded."))
            .catch((err) => vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`));
    }

    async endSession(): Promise<void> {
        const folder = await this.pickFolder();
        if (!folder) {
            return;
        }
        const summary = await vscode.window.showInputBox({ prompt: "Session summary (optional)" }) ?? "";
        try {
            await this.client.endSession(folder.sessionId, summary);
            vscode.window.showInformationMessage("Browski: session ended.");
        } catch (err) {
            vscode.window.showErrorMessage(`Browski: ${(err as Error).message}`);
        }
    }

    async reconnect(): Promise<void> {
        await this.connect();
        if (this.connected) {
            for (const f of vscode.workspace.workspaceFolders ?? []) {
                if (!this.folders.has(f.uri.toString())) {
                    await this.registerFolder(f);
                }
            }
        }
    }

    private async pickFolder(): Promise<RegisteredFolder | undefined> {
        const items = Array.from(this.folders.values());
        if (items.length === 0) {
            vscode.window.showWarningMessage("Browski: no registered workspace folders.");
            return undefined;
        }
        if (items.length === 1) {
            return items[0];
        }
        const pick = await vscode.window.showQuickPick(
            items.map((f) => ({ label: f.fsPath, value: f })),
            { placeHolder: "Select a Browski-registered folder" }
        );
        return pick?.value;
    }
}

let session: BrowskiSession | undefined;

export async function activate(context: vscode.ExtensionContext): Promise<void> {
    session = new BrowskiSession(context);
    await session.start();

    context.subscriptions.push(
        vscode.commands.registerCommand("browski.openContext",       () => session?.openContext()),
        vscode.commands.registerCommand("browski.copyContext",       () => session?.copyContext()),
        vscode.commands.registerCommand("browski.saveDecision",      () => session?.saveDecision()),
        vscode.commands.registerCommand("browski.markFailedAttempt", () => session?.markFailedAttempt()),
        vscode.commands.registerCommand("browski.markHypothesis",    () => session?.markHypothesis()),
        vscode.commands.registerCommand("browski.endSession",        () => session?.endSession()),
        vscode.commands.registerCommand("browski.reconnect",         () => session?.reconnect()),
    );
}

export async function deactivate(): Promise<void> {
    await session?.stop();
    session = undefined;
}
