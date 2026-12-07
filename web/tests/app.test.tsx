import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "../src/App";

const response = (body: unknown): Response => ({ ok: true, status: 200, json: async () => body } as Response);

describe("Mini App", () => {
  afterEach(cleanup);
  beforeEach(() => {
    vi.stubGlobal("crypto", { randomUUID: () => "test-key" });
  });

  it("shows a Telegram-only login error without contacting the API", async () => {
    const fetcher = vi.fn();
    vi.stubGlobal("fetch", fetcher);
    render(<App initData="" />);
    expect((await screen.findByRole("alert")).textContent).toContain("Откройте приложение из личного чата");
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("lets the participant explicitly reserve a place", async () => {
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: string, options?: RequestInit) => {
      calls.push(input);
      if (input.endsWith("/auth/telegram")) return response({ token: "test-token" });
      if (input.endsWith("/workspaces")) return response([{ id: "work", title: "Тестовая группа" }]);
      if (input.endsWith("/sessions") && options?.method !== "POST") {
        return response([{ id: "session", title: "Шу", status: "PREPARING", version: 2, rsvp: "NONE" }]);
      }
      if (input.endsWith("/participation")) return response(null);
      throw new Error(`unexpected route ${input}`);
    }));
    render(<App initData="signed" />);
    expect(await screen.findByRole("heading", { name: "Шу" })).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Иду" }));
    await waitFor(() => expect(calls.some((url) => url.endsWith("/participation"))).toBe(true));
    expect(await screen.findByText("Ответ сохранён.")).not.toBeNull();
  });

  it("does not show the previous group's session after switching workspaces", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: string) => {
      if (input.endsWith("/auth/telegram")) return response({ token: "test-token" });
      if (input.endsWith("/workspaces")) return response([{ id: "one", title: "Первая" }, { id: "two", title: "Вторая" }]);
      if (input.includes("/one/sessions")) return response([{ id: "a", title: "Старый чай", status: "READY", version: 1 }]);
      if (input.includes("/two/sessions")) return response([{ id: "b", title: "Новый чай", status: "READY", version: 1 }]);
      throw new Error(`unexpected route ${input}`);
    }));
    render(<App initData="signed" />);
    expect(await screen.findByRole("heading", { name: "Старый чай" })).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Моё" }));
    fireEvent.change(screen.getByLabelText("Группа"), { target: { value: "two" } });
    fireEvent.click(screen.getByRole("button", { name: "Сейчас" }));
    expect(screen.queryByRole("heading", { name: "Старый чай" })).toBeNull();
    expect(await screen.findByRole("heading", { name: "Новый чай" })).not.toBeNull();
  });
});
