import { createHash, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import type { IncomingMessage, OutgoingHttpHeaders, ServerResponse } from "node:http";
import { runAgent } from "./agent.ts";

const maxRequestBytes = 16 * 1024;
const turnTimeoutMs = 120_000;
const shutdown = new AbortController();
const host = process.env.HOST || "127.0.0.1";
const port = Number(process.env.PORT ?? "8080");
const apiToken = process.env.AGENT_API_TOKEN?.trim();

if (!process.env.OPENAI_API_KEY?.trim() || !apiToken) {
  throw new Error("Set OPENAI_API_KEY and AGENT_API_TOKEN before starting the service");
}
if (/\s/.test(apiToken)) {
  throw new Error("AGENT_API_TOKEN must be a single token");
}
if (!Number.isInteger(port) || port < 1 || port > 65535) {
  throw new Error("PORT must be an integer between 1 and 65535");
}

const tokenDigest = digest(apiToken);
let running = false;

function digest(value: string) {
  return createHash("sha256").update(value).digest();
}

function sendJson(
  response: ServerResponse,
  status: number,
  body: object,
  headers: OutgoingHttpHeaders = {},
) {
  if (response.destroyed) return;
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "cache-control": "no-store",
    ...headers,
  });
  response.end(JSON.stringify(body));
}

async function readPrompt(request: IncomingMessage) {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const bytes of request.iterator({ destroyOnReturn: false })) {
    size += bytes.length;
    if (size > maxRequestBytes) return { tooLarge: true } as const;
    chunks.push(bytes);
  }

  const body: unknown = JSON.parse(Buffer.concat(chunks).toString("utf8"));
  if (
    typeof body === "object" && body !== null && "prompt" in body &&
    typeof body.prompt === "string" && body.prompt.trim()
  ) {
    return { prompt: body.prompt } as const;
  }
  return {};
}

const server = createServer({ headersTimeout: 10_000, requestTimeout: 15_000 }, async (request, response) => {
  if (request.method === "GET" && request.url === "/healthz") {
    sendJson(response, 200, { status: "ok" });
    return;
  }
  if (request.method !== "POST" || request.url !== "/v1/run") {
    sendJson(response, 404, { error: "not_found" });
    return;
  }

  const token = /^Bearer ([^\s]+)$/i.exec(request.headers.authorization ?? "")?.[1];
  if (!token || !timingSafeEqual(digest(token), tokenDigest)) {
    sendJson(response, 401, { error: "unauthorized" }, {
      "www-authenticate": "Bearer",
      connection: "close",
    });
    return;
  }
  const contentType = request.headers["content-type"]?.split(";", 1)[0].trim().toLowerCase();
  if (contentType !== "application/json") {
    sendJson(response, 415, { error: "expected_json" }, { connection: "close" });
    return;
  }
  if (Number(request.headers["content-length"]) > maxRequestBytes) {
    sendJson(response, 413, { error: "request_too_large" }, { connection: "close" });
    return;
  }

  let input: Awaited<ReturnType<typeof readPrompt>>;
  try {
    input = await readPrompt(request);
  } catch {
    sendJson(response, 400, { error: "invalid_json" });
    return;
  }
  if (input.tooLarge) {
    sendJson(response, 413, { error: "request_too_large" }, { connection: "close" });
    return;
  }
  if (!input.prompt) {
    sendJson(response, 400, { error: "prompt_required" });
    return;
  }
  if (running || shutdown.signal.aborted) {
    sendJson(response, 503, { error: "agent_unavailable" }, { "retry-after": "1" });
    return;
  }
  if (response.destroyed) return;

  running = true;
  const interrupted = new AbortController();
  const timeout = new AbortController();
  const stop = () => interrupted.abort();
  const disconnect = () => {
    if (!response.writableEnded) stop();
  };
  response.once("close", disconnect);
  shutdown.signal.addEventListener("abort", stop, { once: true });
  const timer = setTimeout(() => timeout.abort(), turnTimeoutMs);
  timer.unref();
  const signal = AbortSignal.any([timeout.signal, interrupted.signal]);
  try {
    sendJson(response, 200, await runAgent(input.prompt, signal));
  } catch {
    if (response.destroyed) return;
    if (timeout.signal.aborted) {
      sendJson(response, 504, { error: "agent_timeout" });
    } else if (shutdown.signal.aborted) {
      sendJson(response, 503, { error: "agent_unavailable" });
    } else {
      console.error("Codex agent run failed");
      sendJson(response, 502, { error: "agent_failed" });
    }
  } finally {
    clearTimeout(timer);
    response.off("close", disconnect);
    shutdown.signal.removeEventListener("abort", stop);
    running = false;
  }
});

server.listen(port, host, () => console.log(`Codex agent listening on ${host}:${port}`));
for (const signal of ["SIGTERM", "SIGINT"] as const) {
  process.once(signal, () => {
    shutdown.abort();
    server.close();
  });
}
