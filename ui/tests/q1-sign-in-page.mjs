// Walk through the access point's sign-in page the way a phone does: the page
// opens under the address of the phone's connectivity check, without scripts.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";

const port = 18977;
const server = spawn(
  "go",
  ["test", "-count=1", "-run", "TestServeSignInPageToBrowser", "./internal/q1ap"],
  {
    cwd: fileURLToPath(new URL("../..", import.meta.url)),
    env: { ...process.env, Q1AP_BROWSER_ADDR: `127.0.0.1:${port}` },
    stdio: "inherit",
    detached: true,
  },
);
for (let i = 0; ; i++) {
  try {
    await fetch(`http://127.0.0.1:${port}/`);
    break;
  } catch (error) {
    if (i > 150) throw error;
    await new Promise(resolve => setTimeout(resolve, 200));
  }
}
const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE,
  args: [`--host-resolver-rules=MAP *:80 127.0.0.1:${port}`],
});
try {
  const context = await browser.newContext({
    viewport: { width: 375, height: 740 },
    locale: "en-US",
    javaScriptEnabled: false,
  });
  const page = await context.newPage();
  const probe = "http://captive.apple.com/hotspot-detect.html";
  const first = await page.goto(probe);
  assert.equal(first.status(), 200);
  await page.getByRole("radio", { name: "home" }).check();
  await page.getByRole("textbox", { name: "Password" }).fill("wrong-password");
  await page.getByRole("button", { name: "Connect" }).click();
  await page.getByText("Connecting to").waitFor();
  await page.getByRole("alert").waitFor({ timeout: 10000 });
  assert.equal(await page.getByRole("radio", { name: "home" }).isChecked(), true);
  await page.getByRole("textbox", { name: "Password" }).fill("right-password");
  await page.getByRole("button", { name: "Connect" }).click();
  await page.getByText("http://192.0.2.10/").waitFor({ timeout: 10000 });
  await page.goto(probe);
  assert.equal(await page.title(), "Success");
  console.log("PASS: sign-in page, failed and successful Wi-Fi setup, connectivity check");
} finally {
  await browser.close();
  try {
    process.kill(-server.pid);
  } catch {
    /* The server has stopped. */
  }
}
