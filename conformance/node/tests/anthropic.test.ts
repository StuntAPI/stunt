import { describe, expect, test } from "bun:test";
import Anthropic from "@anthropic-ai/sdk";
import { bootAdapter } from "../helpers";

describe("Anthropic SDK against llm-style", () => {
  test("lists models and assembles a streaming message", async () => {
    const h = await bootAdapter("llm-style");
    try {
      const client = new Anthropic({ apiKey: "sk-test-key", baseURL: h.base, maxRetries: 0 });

      // ===== models.list with current Anthropic bearer authentication =====
      const models = await client.models.list();
      expect(models.data[0]).toMatchObject({ type: "model", display_name: "Synthetic Claude" });

      // ===== Messages SDK consumes stream events into a final message =====
      const stream = client.messages.stream({
        model: models.data[0].id,
        max_tokens: 64,
        messages: [{ role: "user", content: "Hello from the Anthropic SDK" }],
      });
      const message = await stream.finalMessage();
      expect(message.type).toBe("message");
      expect(message.role).toBe("assistant");
      expect(message.content.some((block) => block.type === "text" && block.text.length > 0)).toBe(true);
      expect(message.usage.output_tokens).toBeGreaterThan(0);
    } finally {
      await h.stop();
    }
  }, { timeout: 30_000 });
});
