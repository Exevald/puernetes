export type Workspace = { id: string; title: string };
export type Tea = {
    id: string;
    name: string;
    category: string;
    status: "AVAILABLE" | "UNAVAILABLE" | "ARCHIVED";
    version: number;
};
export type Session = {
    id: string;
    title: string;
    status: "PLANNED" | "PREPARING" | "BREWING" | "READY" | "COMPLETED" | "CANCELED";
    version: number;
    canManage: boolean;
    teaItemID?: string;
    plannedAt?: string;
    rsvp?: "GOING" | "LATER" | "SAVE_CUP" | "SKIP" | "NONE";
};
export type Recipe = {
    id: string;
    scope: "SHARED" | "PERSONAL";
    waterTempC: number;
    massMilligrams: number;
    volumeML: number;
    format: string;
    infusionSeconds: number[];
    notes?: string;
};
export type PollOption = { position: number; title: string; teaID: string | null; votes: number };
export type Poll = {
    id: string;
    status: "OPEN" | "CLOSED";
    closesAt: string;
    version: number;
    winnerPosition: number | null;
    options: PollOption[];
    votedPosition?: number;
};
export type Proposal = { id: string; title: string; votes: number; mine?: boolean };
export type RandomTea = { item: Tea; eligibleCount: number; category: string };

export class ApiError extends Error {
    constructor(public readonly status: number, public readonly code: string, message: string) {
        super(message);
    }
}

function isObject(value: unknown): value is Record<string, unknown> {
    return value !== null && typeof value === "object" && !Array.isArray(value);
}

function parseList<T>(value: unknown, name: string): T[] {
    if (!Array.isArray(value)) throw new Error(`Неверный ответ сервера: ${name}`);
    return value as T[];
}

export class Api {
    constructor(private readonly token: string) {
    }

    private async request<T>(path: string, options: RequestInit = {}, version?: number): Promise<T> {
        const headers = new Headers(options.headers);
        headers.set("Authorization", `Bearer ${this.token}`);
        headers.set("Accept", "application/json");
        if (options.body !== undefined) headers.set("Content-Type", "application/json");
        if (options.method && options.method !== "GET") headers.set("Idempotency-Key", crypto.randomUUID());
        if (version !== undefined) headers.set("If-Match", `"${version}"`);
        const response = await fetch(`/api/v1${path}`, {...options, headers, credentials: "omit"});
        const body: unknown = await response.json().catch(() => null);
        if (!response.ok) {
            const code = isObject(body) && typeof body.code === "string" ? body.code : "REQUEST_FAILED";
            const message = isObject(body) && typeof body.message === "string" ? body.message : "Сервер не ответил. Повторите попытку.";
            throw new ApiError(response.status, code, message);
        }
        return body as T;
    }

    workspaces(): Promise<Workspace[]> {
        return this.request<unknown>("/workspaces").then((value) => parseList<Workspace>(value, "группы"));
    }

    teas(workspaceID: string, query: string, availableOnly = false): Promise<Tea[]> {
        const params = new URLSearchParams({query, availableOnly: String(availableOnly)});
        return this.request<unknown>(`${scope(workspaceID)}/teas?${params}`).then((value) => parseList<Tea>(value, "каталог"));
    }

    recipes(workspaceID: string, teaID: string): Promise<Recipe[]> {
        return this.request<unknown>(`${scope(workspaceID)}/teas/${encodeURIComponent(teaID)}/recipes`)
            .then((value) => parseList<Recipe>(value, "рецепты"));
    }

    sessions(workspaceID: string): Promise<Session[]> {
        return this.request<unknown>(`${scope(workspaceID)}/sessions`)
            .then((value) => parseList<Session>(value, "чаепития"));
    }

    schedules(workspaceID: string): Promise<Session[]> {
        return this.request<unknown>(`${scope(workspaceID)}/schedules`)
            .then((value) => parseList<Session>(value, "расписание"));
    }

    createSession(workspaceID: string, title: string): Promise<Session> {
        return this.request<Session>(`${scope(workspaceID)}/sessions`, {method: "POST", body: JSON.stringify({title})});
    }

    participate(workspaceID: string, session: Session, status: NonNullable<Session["rsvp"]>): Promise<void> {
        return this.request<void>(`${scope(workspaceID)}/sessions/${encodeURIComponent(session.id)}/participation`,
            {method: "POST", body: JSON.stringify({status})}, session.version);
    }

    selectTea(workspaceID: string, session: Session, teaID: string): Promise<Session> {
        return this.request<Session>(`${scope(workspaceID)}/sessions/${encodeURIComponent(session.id)}/tea`,
            {method: "POST", body: JSON.stringify({teaID})}, session.version);
    }

    polls(workspaceID: string): Promise<Poll[]> {
        return this.request<unknown>(`${scope(workspaceID)}/polls`)
            .then((value) => parseList<Poll>(value, "голосования"));
    }

    vote(workspaceID: string, poll: Poll, position: number): Promise<void> {
        return this.request<void>(`${scope(workspaceID)}/polls/${encodeURIComponent(poll.id)}/vote`,
            {method: "POST", body: JSON.stringify({position})}, poll.version);
    }

    proposals(workspaceID: string): Promise<Proposal[]> {
        return this.request<unknown>(`${scope(workspaceID)}/proposals`)
            .then((value) => parseList<Proposal>(value, "предложения"));
    }

    propose(workspaceID: string, title: string): Promise<Proposal> {
        return this.request<Proposal>(`${scope(workspaceID)}/proposals`,
            {method: "POST", body: JSON.stringify({title})});
    }

    random(workspaceID: string, category: string): Promise<RandomTea> {
        return this.request<RandomTea>(`${scope(workspaceID)}/random?${new URLSearchParams({category})}`);
    }
}

function scope(workspaceID: string): string {
    return `/workspaces/${encodeURIComponent(workspaceID)}`;
}

export async function authenticate(initData: string): Promise<Api> {
    if (!initData) throw new Error("Откройте приложение из личного чата с ботом.");
    const response = await fetch("/api/v1/auth/telegram", {
        method: "POST", headers: {"Content-Type": "application/json"},
        body: JSON.stringify({initData}), credentials: "omit",
    });
    const body: unknown = await response.json().catch(() => null);
    if (!response.ok || !isObject(body) || typeof body.token !== "string") {
        throw new Error("Не удалось подтвердить вход через Telegram. Закройте приложение и откройте снова.");
    }
    return new Api(body.token);
}
