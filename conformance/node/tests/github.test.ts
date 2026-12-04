// octokit conformance: baseUrl override + the seeded PAT, issue creates,
// and octokit.paginate walking the Link headers.
import { describe, expect, test } from "bun:test";
import { Octokit } from "octokit";
import { bootAdapter } from "../helpers";

const bootGitHub = () => bootAdapter("github-style");

describe("octokit against github-style", () => {
  test(
    "issue CRUD + paginate over Link headers",
    async () => {
      const h = await bootGitHub();
      try {
        // ===== issue CRUD + paginate over Link headers =====
        const octokit = new Octokit({
          auth: "ghp_pat_token_mock",
          baseUrl: h.base,
        });

        const OWNER = "octocat",
          REPO = "hello-world";

        for (let i = 1; i <= 5; i++) {
          const { data: issue } = await octokit.rest.issues.create({
            owner: OWNER,
            repo: REPO,
            title: `node-conformance ${i}`,
            body: "filed by octokit against stunt",
          });
          expect(issue.number).toBeGreaterThan(0);
        }

        // paginate() follows the Link header through every page.
        const issues = await octokit.paginate(octokit.rest.issues.listForRepo, {
          owner: OWNER,
          repo: REPO,
          per_page: 2,
        });
        const ours = issues.filter((i) => String(i.title).startsWith("node-conformance"));
        expect(ours.length).toBe(5);
        expect(issues.length).toBeGreaterThanOrEqual(6); // + the seeded issue

        // Comment + state transition through the SDK.
        const target = ours[0];
        const { data: cmt } = await octokit.rest.issues.createComment({
          owner: OWNER,
          repo: REPO,
          issue_number: target.number,
          body: "octokit comment",
        });
        expect(cmt.body).toBe("octokit comment");

        const { data: closed } = await octokit.rest.issues.update({
          owner: OWNER,
          repo: REPO,
          issue_number: target.number,
          state: "closed",
        });
        expect(closed.state).toBe("closed");
      } finally {
        await h.stop();
      }
    },
    { timeout: 120_000 },
  );
});

describe("Octokit OAuth app credentials against github-style", () => {
  test("exchanges an S256 code and reads the signed-in user and emails", async () => {
    const h = await bootGitHub();
    try {
      const verifier = "synthetic-oauth-verifier-for-the-octokit-sdk-suite";
      const challenge = Buffer.from(await crypto.subtle.digest(
        "SHA-256", new TextEncoder().encode(verifier),
      )).toString("base64url");
      const redirectUri = "http://localhost:8931/callback?code=stale&next=home";
      const clientId = "synthetic-client";
      const state = "sdk&state";
      const authorized = await fetch(h.base + "/login/oauth/authorize?" + new URLSearchParams({
        client_id: clientId,
        redirect_uri: redirectUri,
        state,
        scope: "read:user user:email",
        code_challenge: challenge,
        code_challenge_method: "S256",
      }), { redirect: "manual" });
      expect(authorized.status).toBe(302);
      const callback = new URL(authorized.headers.get("location")!);
      expect(callback.searchParams.get("state")).toBe(state);
      expect(callback.searchParams.get("next")).toBe("home");
      const codes = callback.searchParams.getAll("code");
      expect(codes).toHaveLength(1);
      expect(codes[0]).not.toBe("stale");

      const exchanged = await fetch(h.base + "/login/oauth/access_token", {
        method: "POST",
        headers: { Accept: "application/json" },
        body: new URLSearchParams({
          client_id: clientId,
          client_secret: "synthetic-secret",
          redirect_uri: redirectUri,
          code: codes[0],
          code_verifier: verifier,
        }),
      });
      expect(exchanged.status).toBe(200);
      const { access_token } = await exchanged.json();
      expect(access_token).toBeTruthy();

      // ===== OAuth app access token authenticates Octokit profile and email reads =====
      const github = new Octokit({ baseUrl: h.base, auth: access_token });
      const { data: user } = await github.rest.users.getAuthenticated();
      expect(Number.isInteger(user.id)).toBe(true);
      expect(user.login).toBe(`stunt-user-${user.id}`);
      const { data: emails } = await github.rest.users.listEmailsForAuthenticatedUser();
      expect(emails).toContainEqual({
        email: `stunt-user-${user.id}@example.test`,
        primary: true,
        verified: true,
        visibility: "private",
      });
    } finally {
      await h.stop();
    }
  }, { timeout: 30_000 });
});
