import { beforeEach, describe, expect, it, vi } from "vitest";
import { Api, authenticate } from "../src/api";

const response = (body: unknown, status = 200): Response => ({
  ok: status >= 200 && status < 300,
  status,
  json: async () => body,
} as Response);

describe("Mini App API client", () => {
  beforeEach(() => {
    vi.stubGlobal("crypto", { randomUUID: () => "test-request-id" });
  });

  it("refuses to open outside Telegram without initData", async () => {
    const fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    await expect(authenticate("")).rejects.toThrow("Откройте приложение из личного чата");
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("keeps auth data out of later requests and versions a vote", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(response({ token: "short-token" })).mockResolvedValueOnce(response(null));
    vi.stubGlobal("fetch", fetcher);
    const api = await authenticate("signed=private");
    await api.vote("workspace", { id: "poll", status: "OPEN", version: 3, closesAt: "", winnerPosition: null, options: [] }, 2);
    const [url, options] = fetcher.mock.calls[1] as [string, RequestInit];
    const headers = new Headers(options.headers);
    expect(url).toBe("/api/v1/workspaces/workspace/polls/poll/vote");
    expect(headers.get("Authorization")).toBe("Bearer short-token");
    expect(headers.get("Idempotency-Key")).toBe("test-request-id");
    expect(headers.get("If-Match")).toBe('"3"');
    expect(options.body).toBe('{"position":2}');
    expect(JSON.stringify(options)).not.toContain("signed=private");
  });

  it("reports conflicts with a useful message", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response({ code: "CONFLICT", message: "Changed" }, 409)));
    const api = new Api("token");
    await expect(api.propose("work", "Шу")).rejects.toMatchObject({ status: 409, code: "CONFLICT" });
  });
});
