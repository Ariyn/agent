import { chromium } from "playwright";
import type { Page, Route } from "playwright";

const maxElements = 24;
const maxLabelLength = 120;
const actionTimeoutMs = 5_000;
const viewport = { width: 1280, height: 720 };
const controlRoles = new Set([
  "button", "link", "textbox", "searchbox", "checkbox", "radio", "switch",
  "combobox", "listbox", "option", "tab", "menuitem", "menuitemcheckbox",
  "menuitemradio", "slider", "spinbutton", "treeitem",
]);
const textRoles = new Set(["heading", "paragraph", "status", "alert", "listitem", "cell"]);

type Box = { x: number; y: number; width: number; height: number };
type SnapshotNode = {
  role: string;
  ref?: string;
  name?: string;
  text?: string;
  cursor?: string;
  box?: Box;
  disabled?: boolean;
  checked?: boolean | "mixed";
  selected?: boolean;
  children?: (SnapshotNode | string)[];
};

export class BrowserActionError extends Error {}

export function allowedTarget(url: string, origin: string) {
  const target = new URL(url);
  if (!target.href.startsWith(`${origin}/`)) {
    throw new BrowserActionError(`Use an HTTP(S) URL at ${origin} without credentials.`);
  }
  return target.href;
}

async function loadResource(route: Route, origin: string, readOnly: boolean) {
  const request = route.request();
  if (new URL(request.url()).origin !== origin || (readOnly && !["GET", "HEAD"].includes(request.method()))) {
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

export async function openBrowserPage(origin: string, readOnly: boolean) {
  const browser = await chromium.launch({ headless: true, chromiumSandbox: true, timeout: 8_000 });
  try {
    const context = await browser.newContext({ acceptDownloads: false, serviceWorkers: "block", viewport });
    await context.route("**/*", (route) => loadResource(route, origin, readOnly).catch(() => route.abort().catch(() => {})));
    await context.routeWebSocket("**/*", (socket) => socket.close());
    return { browser, page: await context.newPage() };
  } catch (error) {
    await browser.close().catch(() => {});
    throw error;
  }
}

function* topLevelNodes(children: (SnapshotNode | string)[]): Generator<SnapshotNode> {
  for (const node of children) {
    // Playwright reports iframe children in their own viewport coordinates.
    if (typeof node === "string" || node.role === "iframe") continue;
    yield node;
    if (node.children) yield* topLevelNodes(node.children);
  }
}

function intersectsViewport(box: Box | undefined, viewport: { width: number; height: number }) {
  return box && box.width > 0 && box.height > 0 &&
    box.x < viewport.width && box.y < viewport.height &&
    box.x + box.width > 0 && box.y + box.height > 0;
}

function isOnScreen(page: Page, ref: string) {
  return page.getByRef(ref).evaluate((element) => new Promise<boolean>((resolve) => {
    const observer = new IntersectionObserver(([entry]) => {
      clearTimeout(timeout);
      observer.disconnect();
      const visible = (entry as IntersectionObserverEntry & { isVisible: boolean }).isVisible;
      resolve(entry.intersectionRatio > 0 && visible);
    }, { trackVisibility: true, delay: 100 } as IntersectionObserverInit);
    const timeout = setTimeout(() => {
      observer.disconnect();
      resolve(false);
    }, 500);
    observer.observe(element);
  }), undefined, { timeout: 500 }).catch(() => false);
}

export class BrowserSession {
  private readonly origin: string;
  private opened?: ReturnType<typeof openBrowserPage>;
  private readonly refs = new Map<string, string>();
  private snapshotId = 0;

  constructor(origin: string) {
    this.origin = origin;
  }

  async close() {
    const opened = this.opened;
    this.opened = undefined;
    this.refs.clear();
    const session = await opened?.catch(() => undefined);
    await session?.browser.close();
  }

  private async currentPage() {
    const page = (await this.opened)?.page;
    if (!page || page.isClosed()) {
      throw new BrowserActionError("Open a page with browser_observe and a URL first.");
    }
    return page;
  }

  async observe({ url, query }: { url?: string; query?: string }, signal: AbortSignal) {
    this.refs.clear();
    if (url) {
      const target = allowedTarget(url, this.origin);
      if ((await this.opened)?.page.isClosed()) await this.close();
      this.opened ??= openBrowserPage(this.origin, false).catch((error) => {
        this.opened = undefined;
        throw error;
      });
      const page = await this.currentPage();
      const response = await page.goto(target, { waitUntil: "domcontentloaded", timeout: 12_000, signal });
      if (response && !response.ok()) throw new BrowserActionError(`Page returned HTTP ${response.status()}.`);
    }

    const page = await this.currentPage();
    const currentUrl = allowedTarget(page.url(), this.origin);
    const snapshot = await page.ariaSnapshotJSON({ mode: "ai", boxes: true, timeout: actionTimeoutMs, signal }) as SnapshotNode[];
    const search = query?.trim().toLowerCase();
    const snapshotId = ++this.snapshotId;
    const candidates = [];
    for (const node of topLevelNodes(snapshot)) {
      if (!node.ref || !intersectsViewport(node.box, viewport)) continue;
      const isControl = controlRoles.has(node.role) || node.cursor === "pointer";
      const isText = textRoles.has(node.role);
      if (!isControl && !isText) continue;
      const label = (
        node.name ||
        (isText && node.text) ||
        (isText && node.children?.filter((child) => typeof child === "string").join(" ")) ||
        ""
      ).replace(/\s+/g, " ").trim();
      if ((!isControl && !label) || (search && !`${node.role} ${label}`.toLowerCase().includes(search))) continue;
      candidates.push({
        ref: node.ref,
        role: node.role,
        label: label.slice(0, maxLabelLength),
        ...(node.disabled && { disabled: true }),
        ...(node.selected && { selected: true }),
        ...(node.checked !== undefined && { checked: node.checked }),
      });
    }

    const visible = [];
    for (let start = 0; start < candidates.length && visible.length <= maxElements; start += maxElements) {
      signal.throwIfAborted();
      const batch = candidates.slice(start, start + maxElements);
      const onScreen = await Promise.all(batch.map(({ ref }) => isOnScreen(page, ref)));
      visible.push(...batch.filter((_, index) => onScreen[index]));
    }
    signal.throwIfAborted();
    const elements = visible.slice(0, maxElements).map(({ ref: nativeRef, ...element }) => {
      const ref = `${snapshotId}:${nativeRef}`;
      this.refs.set(ref, nativeRef);
      return { ref, ...element };
    });
    return {
      url: currentUrl,
      title: (await page.title()).slice(0, maxLabelLength),
      elements,
      truncated: visible.length > maxElements,
    };
  }

  private takeRef(page: Page, ref: string) {
    allowedTarget(page.url(), this.origin);
    const element = this.refs.get(ref);
    if (!element) {
      throw new BrowserActionError("Use browser_observe to get a current element reference.");
    }
    this.refs.clear();
    return page.getByRef(element);
  }

  async click(ref: string, signal: AbortSignal) {
    const page = await this.currentPage();
    await this.takeRef(page, ref).click({ scroll: "none", timeout: actionTimeoutMs, signal });
    return { url: page.url() };
  }

  async type(ref: string, text: string, signal: AbortSignal) {
    const page = await this.currentPage();
    await this.takeRef(page, ref).fill(text, { timeout: actionTimeoutMs, signal });
    return { url: page.url() };
  }

  async scroll(deltaY: number, ref?: string) {
    const page = await this.currentPage();
    allowedTarget(page.url(), this.origin);
    const target = ref ? await this.takeRef(page, ref).elementHandle({ timeout: actionTimeoutMs }) : null;
    this.refs.clear();
    try {
      const scrollY = await page.evaluate(({ target, top }) => {
        for (let node = target; node; node = node.parentElement) {
          const overflow = getComputedStyle(node).overflowY;
          if (node.scrollHeight > node.clientHeight && ["auto", "scroll"].includes(overflow)) {
            node.scrollBy({ top, behavior: "instant" });
            return node.scrollTop;
          }
        }
        window.scrollBy({ top, behavior: "instant" });
        return window.scrollY;
      }, { target, top: deltaY });
      return { url: page.url(), scrollY };
    } finally {
      await target?.dispose();
    }
  }
}
