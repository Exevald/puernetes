import {readFileSync, existsSync} from "node:fs";
import {resolve} from "node:path";
import {describe, expect, it} from "vitest";

describe("deployed Mini App assets", () => {
    it("loads its script and stylesheet from the server root", () => {
        const dist = resolve(import.meta.dirname, "../dist");
        const html = readFileSync(resolve(dist, "index.html"), "utf8");
        const paths = [...html.matchAll(/(?:src|href)="(\/assets\/[^\"]+)"/g)]
            .map((match) => match[1]);
        expect(paths.length).toBeGreaterThanOrEqual(2);
        for (const asset of paths) {
            expect(existsSync(resolve(dist, asset!.slice(1)))).toBe(true);
        }
    });
});
