import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:http";
import { test } from "node:test";
import { setTimeout } from "node:timers/promises";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

test("observes rendered controls and tracks changes across browser actions", { timeout: 35_000 }, async (t) => {
  const submitted = [];
  const fixture = createServer(async (request, response) => {
    if (request.method === "POST" && request.url === "/save") {
      for await (const data of request) submitted.push(data.toString());
      response.end("saved");
      return;
    }

    response.setHeader("content-type", "text/html; charset=utf-8");
    if (request.url === "/dense") {
      response.end(Array.from({ length: 32 }, (_, index) => `<button>Choice ${index}</button>`).join(" "));
      return;
    }
    response.end(`
      <title>Browser controls</title>
      <h1 id="ready"></h1>
      <label>Note <input id="note" value="prefilled text"></label>
      <input aria-label="Password" type="password" value="private fixture text">
      <button id="save" type="button">Save note</button>
      <p role="status" id="status"></p>
      <div style="height:100px; overflow:auto">
        <button>Panel start</button>
        <div style="height:200px"></div>
        <button>Panel end</button>
      </div>
      <div style="position:relative; width:180px; height:30px">
        <button style="position:absolute">Covered button</button>
        <div style="position:absolute; inset:0; background:white"></div>
      </div>
      <div style="height:850px"></div>
      <button>Below the first viewport</button>
      <script>
        document.getElementById("ready").textContent = "Ready after rendering";
        document.getElementById("save").onclick = async () => {
          const text = document.getElementById("note").value;
          await fetch("/save", { method: "POST", body: text });
          document.getElementById("status").textContent = "Saved " + text;
        };
      </script>
    `);
  });
  fixture.listen(0, "127.0.0.1");
  t.after(() => new Promise((resolve) => fixture.close(resolve)));
  await once(fixture, "listening");

  const origin = `http://127.0.0.1:${fixture.address().port}`;
  const client = new Client({ name: "browser-test", version: "0.1.0" });
  t.after(() => client.close());
  await client.connect(new StdioClientTransport({
    command: process.execPath,
    args: ["src/playwright-mcp.ts"],
    env: { PLAYWRIGHT_ORIGIN: origin, PLAYWRIGHT_BROWSERS_PATH: "0" },
  }));

  const call = (name, args = {}) => client.callTool({ name, arguments: args });
  const run = async (name, args) => {
    const result = await call(name, args);
    assert.notEqual(result.isError, true, JSON.stringify(result));
    return result.structuredContent;
  };
  const refFor = (snapshot, label) => {
    const element = snapshot.elements.find((entry) => entry.label === label);
    assert.ok(element, `Missing ${label} in ${JSON.stringify(snapshot.elements)}`);
    return element.ref;
  };

  assert.equal((await call("browser_observe")).isError, true);
  const first = await run("browser_observe", { url: origin });
  refFor(first, "Ready after rendering");
  const note = refFor(first, "Note");
  const oldSave = refFor(first, "Save note");
  assert.ok(!JSON.stringify(first).includes("prefilled text"));
  assert.ok(!JSON.stringify(first).includes("private fixture text"));
  for (const hidden of ["Panel end", "Covered button", "Below the first viewport"]) {
    assert.ok(!first.elements.some(({ label }) => label === hidden), `${hidden} should be out of view`);
  }

  await run("browser_type", { ref: note, text: "hello browser" });
  assert.equal((await call("browser_click", { ref: oldSave })).isError, true);
  const afterTyping = await run("browser_observe");
  await run("browser_click", { ref: refFor(afterTyping, "Save note") });
  let afterClick = await run("browser_observe", { query: "Saved hello browser" });
  for (let retry = 0; !afterClick.elements.length && retry < 10; retry++) {
    await setTimeout(50);
    afterClick = await run("browser_observe", { query: "Saved hello browser" });
  }
  refFor(afterClick, "Saved hello browser");
  assert.equal(submitted.join(""), "hello browser");

  const panel = await run("browser_observe", { query: "Panel start" });
  const paneScroll = await run("browser_scroll", { ref: refFor(panel, "Panel start"), deltaY: 250 });
  assert.ok(paneScroll.scrollY > 0);
  refFor(await run("browser_observe"), "Panel end");

  const pageScroll = await run("browser_scroll", { deltaY: 900 });
  assert.ok(pageScroll.scrollY > 0);
  refFor(await run("browser_observe"), "Below the first viewport");

  const dense = await run("browser_observe", { url: origin + "/dense" });
  assert.equal(dense.elements.length, 24);
  assert.equal(dense.truncated, true);
  const narrowed = await run("browser_observe", { query: "Choice 31" });
  assert.equal(narrowed.elements.length, 1);
  refFor(narrowed, "Choice 31");
});
