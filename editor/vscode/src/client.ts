import * as http from "http";
import { URL } from "url";

export interface RegisterResponse {
    project_id: string;
    session_id: string;
    name: string;
    path: string;
    status: string;
}

export interface ContextPacket {
    project: string;
    project_id: string;
    current_branch: string;
    active_files: string[];
    recent_events: Array<{ type: string; payload: string; timestamp: string }>;
    decisions: Array<{ description: string; outcome: string; timestamp: string }>;
    last_session: { ide: string; started_at: string; ended_at?: string; summary: string };
    failed_attempts: string[];
    hypotheses: string[];
    generated_at: string;
}

export class BrowskiClient {
    constructor(private base: string) {}

    setBase(base: string): void {
        this.base = base.replace(/\/+$/, "");
    }

    health(): Promise<{ status: string; version: string }> {
        return this.request("GET", "/health");
    }

    registerProject(path: string, ide: string): Promise<RegisterResponse> {
        return this.request("POST", "/project/register", { path, ide });
    }

    getContext(path: string, format: "json" | "text" = "json"): Promise<ContextPacket | string> {
        const q = new URLSearchParams({ path });
        if (format === "text") {
            q.set("format", "text");
            return this.requestRaw("GET", `/context?${q.toString()}`);
        }
        return this.request("GET", `/context?${q.toString()}`);
    }

    recordEvent(projectPath: string, sessionId: string, type: string, payload: string): Promise<unknown> {
        return this.request("POST", "/event", {
            project_path: projectPath,
            session_id: sessionId,
            type,
            payload,
        });
    }

    saveDecision(projectPath: string, description: string, ctx: string, outcome: string): Promise<unknown> {
        return this.request("POST", "/decision", {
            project_path: projectPath,
            description,
            context: ctx,
            outcome,
        });
    }

    endSession(sessionId: string, summary: string): Promise<unknown> {
        return this.request("POST", "/session/end", {
            session_id: sessionId,
            summary,
        });
    }

    private request<T>(method: string, path: string, body?: unknown): Promise<T> {
        return this.requestRaw(method, path, body).then((text) => {
            if (!text) {
                return undefined as unknown as T;
            }
            return JSON.parse(text) as T;
        });
    }

    private requestRaw(method: string, path: string, body?: unknown): Promise<string> {
        const url = new URL(this.base + path);
        const data = body === undefined ? undefined : Buffer.from(JSON.stringify(body), "utf8");
        const opts: http.RequestOptions = {
            method,
            hostname: url.hostname,
            port: url.port || 80,
            path: url.pathname + url.search,
            headers: {
                Accept: "application/json, text/plain",
                ...(data ? { "Content-Type": "application/json", "Content-Length": data.length } : {}),
            },
            timeout: 5000,
        };

        return new Promise<string>((resolve, reject) => {
            const req = http.request(opts, (res) => {
                const chunks: Buffer[] = [];
                res.on("data", (c: Buffer) => chunks.push(c));
                res.on("end", () => {
                    const text = Buffer.concat(chunks).toString("utf8");
                    if ((res.statusCode ?? 0) >= 400) {
                        reject(new Error(`browski ${res.statusCode}: ${text || res.statusMessage}`));
                        return;
                    }
                    resolve(text);
                });
            });
            req.on("timeout", () => {
                req.destroy(new Error("browski daemon timed out"));
            });
            req.on("error", (err) => {
                if ((err as NodeJS.ErrnoException).code === "ECONNREFUSED") {
                    reject(new Error("Browski daemon is not running. Start it with `browski run` or `browski install`."));
                    return;
                }
                reject(err);
            });
            if (data) {
                req.write(data);
            }
            req.end();
        });
    }
}
