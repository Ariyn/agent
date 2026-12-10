import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { chromium } from "playwright";
import type { Route } from "playwright";
import { z } from "zod";

const allowedUrl = URL.parse(process.env.PLAYWRIGHT_ORIGIN ?? "");
if (
  !allowedUrl || !["http:", "https:"].includes(allowedUrl.protocol) ||
  allowedUrl.username || allowedUrl.password ||
  allowedUrl.href !== `${allowedUrl.origin}/`
) {
  throw new Error("PLAYWRIGHT_ORIGIN must be an HTTP(S) origin without credentials or a path");
}
const origin = allowedUrl.origin;
const maxTextLength = 8_000;

const server = new McpServer({ name: "playwright", version: "0.1.0" });

function toolError(text: string) {
  return { isError: true, content: [{ type: "text" as const, text }] };
}

async function loadResource(route: Route) {
  const request = route.request();
  if (new URL(request.url()).origin !== origin || !["GET", "HEAD"].includes(request.method())) {
    await route.abort();
    return;
  }

  // Inspect the first response before Chromium can follow a redirect.
  const response = await route.fetch({ maxRedirects: 0, timeout: 10_000 });
  try {
    if (response.status() >= 300 && response.status() < 400) {
      await route.abort();
      return;
    }
    await route.fulfill({ response });
  } finally {
    await response.dispose();
  }
}

server.registerTool(
  "read_page",
  {
    title: "Read a web page",
    description: `Read the rendered title and visible text of an HTTP(S) page at ${origin}.`,
    inputSchema: { url: z.string().max(2048).url().describe(`An absolute page URL at ${origin}`) },
    outputSchema: {
      url: z.string(),
      title: z.string(),
      text: z.string().max(maxTextLength),
      truncated: z.boolean(),
    },
    annotations: { readOnlyHint: true, openWorldHint: true },
  },
  async ({ url }, { signal }) => {
    const target = new URL(url);
    if (target.protocol !== allowedUrl.protocol || target.origin !== origin || target.username || target.password) {
      return toolError(`Use an HTTP(S) URL at ${origin} without credentials.`);
    }

    try {
      signal.throwIfAborted();
      const browser = await chromium.launch({ headless: true, chromiumSandbox: true, timeout: 8_000 });
      const cancel = () => void browser.close().catch(() => {});
      signal.addEventListener("abort", cancel, { once: true });
      try {
        signal.throwIfAborted();
        const context = await browser.newContext({ acceptDownloads: false, serviceWorkers: "block" });
        await context.route("**/*", (route) => loadResource(route).catch(() => route.abort().catch(() => {})));
        await context.routeWebSocket("**/*", (socket) => socket.close());
        const page = await context.newPage();
        const response = await page.goto(target.href, { waitUntil: "load", timeout: 12_000 });
        if (!response?.ok()) return toolError(`Page returned HTTP ${response?.status() ?? "unknown"}.`);

        const text = (await page.locator("body").innerText({ timeout: 3_000 })).trim();
        const result = {
          url: page.url(),
          title: await page.title(),
          text: text.slice(0, maxTextLength),
          truncated: text.length > maxTextLength,
        };
        return {
          content: [{ type: "text" as const, text: JSON.stringify(result) }],
          structuredContent: result,
        };
      } finally {
        signal.removeEventListener("abort", cancel);
        await browser.close();
      }
    } catch {
      return toolError("Could not read the page. Check Chromium installation, page availability, and redirects.");
    }
  },
);

await server.connect(new StdioServerTransport());
