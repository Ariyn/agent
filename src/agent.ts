import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Codex } from "@openai/codex-sdk";

const instructions = "You are an engineering assistant. Respond in the user's language and state any assumptions that affect your answer.";

export async function runAgent(prompt: string, signal: AbortSignal) {
  const home = await mkdtemp(join(tmpdir(), "codex-agent-"));
  const codexHome = join(home, ".codex");
  const workspace = join(home, "workspace");

  try {
    await Promise.all([mkdir(codexHome), mkdir(workspace)]);
    signal.throwIfAborted();
    const codex = new Codex({
      apiKey: process.env.CODEX_API_KEY?.trim(),
      env: {
        HOME: home,
        CODEX_HOME: codexHome,
        TMPDIR: home,
        PATH: "/usr/local/bin:/usr/bin:/bin",
      },
      config: {
        developer_instructions: instructions,
        features: { shell_tool: false },
        history: { persistence: "none" },
        shell_environment_policy: { inherit: "none" },
      },
    });
    const thread = codex.startThread({
      model: process.env.CODEX_MODEL || undefined,
      workingDirectory: workspace,
      skipGitRepoCheck: true,
      sandboxMode: "read-only",
      approvalPolicy: "never",
      networkAccessEnabled: false,
      webSearchMode: "disabled",
    });
    const turn = await thread.run(prompt, { signal });
    if (!turn.finalResponse) throw new Error("Codex returned no final response");
    return { response: turn.finalResponse, usage: turn.usage };
  } finally {
    await rm(home, { recursive: true, force: true });
  }
}
