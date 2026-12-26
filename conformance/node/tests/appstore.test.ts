import { expect, test } from "bun:test";
import { Environment, SignedDataVerifier } from "@apple/app-store-server-library";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { bootAdapter } from "../helpers";

test("App Store Server Library verifies a renewal extension and its notification", async () => {
  const root = resolve(import.meta.dir, "../../..");
  const dir = mkdtempSync(join(tmpdir(), "appstore-"));
  const tool = join(dir, "stores");
  const data = join(dir, "data");
  const h = await bootAdapter("apple-appstore-server-style");
  try {
    execFileSync("go", ["build", "-p", "1", "-o", tool, "./examples/store-payments"], { cwd: root });
    execFileSync(tool, ["-out", data]);
    const seed = await fetch(h.base + "/_stunt/store", {
      method: "PUT",
      headers: { "X-Stunt-Fixture": "1", "Content-Type": "application/json" },
      body: readFileSync(join(data, "apple-renewable.json")),
    });
    expect(seed.status).toBe(200);
    const verifier = new SignedDataVerifier(
      [readFileSync(join(data, "apple-root.der"))], false, Environment.SANDBOX, "test.example.store",
    );
    // ===== Verify signed transaction and renewal after extending the paid period =====
    const response = await fetch(h.base + "/inApps/v1/subscriptions/extend/1001", {
      method: "PUT",
      headers: {
        Authorization: "Bearer " + readFileSync(join(data, "apple.jwt"), "utf8"),
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        requestIdentifier: "00000000-0000-4000-8000-000000000001",
        extendByDays: 7, extendReasonCode: 1,
      }),
    });
    expect(response.status).toBe(200);
    const { effectiveDate } = await response.json();
    const sink = new URL(h.sinkUrl);
    sink.hostname = "127.0.0.1";
    const sender = Bun.spawn([tool, "-queue", h.base + "/_stunt/delivery", "-to", sink.href]);
    expect(await sender.exited).toBe(0);
    expect(h.deliveries()).toHaveLength(1);
    const { signedPayload } = JSON.parse(h.deliveries()[0].body);
    const event = await verifier.verifyAndDecodeNotification(signedPayload);
    expect(event.notificationType).toBe("RENEWAL_EXTENDED");
    const tx = await verifier.verifyAndDecodeTransaction(event.data!.signedTransactionInfo!);
    const renewal = await verifier.verifyAndDecodeRenewalInfo(event.data!.signedRenewalInfo!);
    expect(tx.originalTransactionId).toBe("1001");
    expect(tx.expiresDate).toBe(effectiveDate);
    expect(renewal.renewalDate).toBe(effectiveDate);
  } finally {
    await h.stop();
    rmSync(dir, { recursive: true, force: true });
  }
}, 60000);
