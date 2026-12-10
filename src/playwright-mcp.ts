import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { z } from "zod";
import { allowedTarget, BrowserActionError, BrowserSession, openBrowserPage } from "./playwright-browser.ts";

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
const browserSession = new BrowserSession(origin);
const pageUrl = z.string().max(2048).url().describe(`An absolute page URL at ${origin}`);
const elementRef = z.string().max(32).describe("An element reference from the latest browser_observe result");
let browserBusy = false;

function toolError(text: string) {
  return { isError: true, content: [{ type: "text" as const, text }] };
}

function toolResult(result: Record<string, unknown>) {
  return {
    content: [{ type: "text" as const, text: JSON.stringify(result) }],
    structuredContent: result,
  };
}

async function browserAction(run: () => Promise<Record<string, unknown>>) {
  if (browserBusy) return toolError("Wait for the previous browser action to finish.");
  browserBusy = true;
  try {
    return toolResult(await run());
  } catch (error) {
    const message = error instanceof BrowserActionError
      ? error.message
      : "Browser action failed. Use browser_observe to check the current page before retrying.";
    return toolError(message);
  } finally {
    browserBusy = false;
  }
}

server.registerTool(
  "read_page",
  {
    title: "Read a web page",
    description: `Read the rendered title and visible text of an HTTP(S) page at ${origin}.`,
    inputSchema: { url: pageUrl },
    outputSchema: {
      url: z.string(),
      title: z.string(),
      text: z.string().max(maxTextLength),
      truncated: z.boolean(),
    },
    annotations: { readOnlyHint: true, openWorldHint: true },
  },
  async ({ url }, { signal }) => {
    try {
      const target = allowedTarget(url, origin);
      signal.throwIfAborted();
      const { browser, page } = await openBrowserPage(origin, true);
      const cancel = () => void browser.close().catch(() => {});
      signal.addEventListener("abort", cancel, { once: true });
      try {
        signal.throwIfAborted();
        const response = await page.goto(target, { waitUntil: "load", timeout: 12_000 });
        if (!response?.ok()) return toolError(`Page returned HTTP ${response?.status() ?? "unknown"}.`);

        const text = (await page.locator("body").innerText({ timeout: 3_000 })).trim();
        return toolResult({
          url: page.url(),
          title: await page.title(),
          text: text.slice(0, maxTextLength),
          truncated: text.length > maxTextLength,
        });
      } finally {
        signal.removeEventListener("abort", cancel);
        await browser.close();
      }
    } catch (error) {
      if (error instanceof BrowserActionError) return toolError(error.message);
      return toolError("Could not read the page. Check Chromium installation, page availability, and redirects.");
    }
  },
);

server.registerTool(
  "browser_observe",
  {
    description: "Open a URL or observe the current browser viewport. Returns short labels and references for visible controls and text. Use query to narrow busy views.",
    inputSchema: { url: pageUrl.optional(), query: z.string().max(120).optional() },
    outputSchema: {
      url: z.string(),
      title: z.string(),
      elements: z.array(z.object({
        ref: z.string(),
        role: z.string(),
        label: z.string(),
        disabled: z.boolean().optional(),
        selected: z.boolean().optional(),
        checked: z.union([z.boolean(), z.literal("mixed")]).optional(),
      })),
      truncated: z.boolean(),
    },
    annotations: { readOnlyHint: true, openWorldHint: true },
  },
  (input, { signal }) => browserAction(() => browserSession.observe(input, signal)),
);

server.registerTool(
  "browser_click",
  {
    description: "Click an observed element. Observe again to get references for the updated viewport.",
    inputSchema: { ref: elementRef },
    outputSchema: { url: z.string() },
  },
  ({ ref }, { signal }) => browserAction(() => browserSession.click(ref, signal)),
);

server.registerTool(
  "browser_type",
  {
    description: "Replace the text of an observed editable field. Observe again after the input.",
    inputSchema: { ref: elementRef, text: z.string().max(4096) },
    outputSchema: { url: z.string() },
  },
  ({ ref, text }, { signal }) => browserAction(() => browserSession.type(ref, text, signal)),
);

server.registerTool(
  "browser_scroll",
  {
    description: "Scroll the page, or the nearest scrollable area containing ref. Positive deltaY scrolls down. Observe again after scrolling.",
    inputSchema: { deltaY: z.number().int().min(-2000).max(2000), ref: elementRef.optional() },
    outputSchema: { url: z.string(), scrollY: z.number() },
  },
  ({ deltaY, ref }) => browserAction(() => browserSession.scroll(deltaY, ref)),
);

server.server.onclose = () => void browserSession.close().catch(() => {});
process.stdin.once("end", () => void server.close().catch(() => {}));
await server.connect(new StdioServerTransport());
