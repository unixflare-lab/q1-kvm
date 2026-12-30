// Use the real card with a fake device: nothing may be saved without the
// confirmation, because saving restarts the Q1.
import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { createServer } from "vite";

const entry = `
import React from "react";
import { createRoot } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import "/src/index.css";
import { useRTCStore } from "/src/hooks/stores.ts";
import UsbNetworkCard from "/src/components/UsbNetworkCard.tsx";
import { setLocale } from "/localization/paraglide/runtime.js";
setLocale(new URLSearchParams(location.search).get("lang") ?? "en", { reload: false });
window.device = { enabled: false, adapter: "rndis", active: false, connected: false, ethernet: true, serialConsole: false };
window.saved = [];
const channel = new EventTarget();
channel.readyState = "open";
channel.send = text => {
  const { id, method, params } = JSON.parse(text);
  let result = null;
  if (method === "getQ1UsbNetwork") result = window.device;
  if (method === "setQ1UsbNetwork") { window.saved.push(params); Object.assign(window.device, params); }
  queueMicrotask(() => channel.dispatchEvent(new MessageEvent("message", { data: JSON.stringify({ jsonrpc: "2.0", id, result }) })));
};
useRTCStore.setState({ rpcDataChannel: channel });
createRoot(document.getElementById("root")).render(React.createElement(RouterProvider, { router: createMemoryRouter([
  { path: "/", element: React.createElement("div", { className: "max-w-2xl p-6" }, React.createElement(UsbNetworkCard)) },
]) }));
`;
const server = await createServer({
  root: fileURLToPath(new URL("..", import.meta.url)),
  logLevel: "error",
  server: { host: "127.0.0.1", port: 0 },
  plugins: [
    {
      name: "card-page",
      resolveId: id => (id === "/card-entry.js" ? id : undefined),
      load: id => (id === "/card-entry.js" ? entry : undefined),
      configureServer(s) {
        s.middlewares.use(async (req, res, next) => {
          if (!req.url.startsWith("/card.html")) return next();
          res.setHeader("Content-Type", "text/html");
          res.end(
            await s.transformIndexHtml(
              "/card.html",
              '<!doctype html><div id="root"></div><script type="module" src="/card-entry.js"></script>',
            ),
          );
        });
      },
    },
  ],
});
await server.listen();
const origin = "http://127.0.0.1:" + server.httpServer.address().port;
const browser = await chromium.launch({
  executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE,
});
try {
  const page = await browser.newPage({ viewport: { width: 760, height: 460 } });
  page.on("pageerror", error => console.error("page error:", error.message));
  page.setDefaultTimeout(10000);
  const saved = () => page.evaluate(() => window.saved);
  const shot = async name => {
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/${name}.png` });
  };
  await page.goto(origin + "/card.html");
  const card = page.getByTestId("usb-network-settings");
  await card.waitFor({ timeout: 40000 });
  const box = card.getByRole("checkbox");
  const status = card.getByRole("status");
  const apply = page.getByRole("button", { name: "Save and restart" });
  assert.equal(await box.isChecked(), false);
  assert.match(await status.textContent(), /Switched off/);

  // While it is off, choosing an adapter only prepares the choice.
  await card.getByRole("combobox").selectOption("ecm");
  await box.click();
  await apply.waitFor();
  await page.getByRole("button", { name: "Cancel" }).click();
  await apply.waitFor({ state: "detached" });
  assert.deepEqual(await saved(), []);
  assert.equal(await box.isChecked(), false);

  await box.click();
  await apply.click();
  await apply.waitFor({ state: "detached" });
  assert.deepEqual(await saved(), [{ enabled: true, adapter: "ecm" }]);
  assert.equal(await box.isChecked(), true);

  for (const [device, text] of [
    [{ active: false }, /did not start/],
    [{ active: true, ethernet: false }, /No Ethernet cable/],
    [{ ethernet: true, connected: false }, /Waiting for the computer/],
    [{ connected: true }, /computer is connected/],
  ]) {
    await page.evaluate(d => Object.assign(window.device, d), device);
    await page.waitForFunction(
      source => new RegExp(source).test(document.querySelector('[role="status"]').textContent),
      text.source,
      { timeout: 8000 },
    );
  }

  await page.goto(origin + "/card.html?lang=ru");
  await card.getByText("Интернет через USB").waitFor();
  await shot("card");
  await box.click();
  await page.getByText("Перезагрузить Q1?").waitFor();
  await page.waitForTimeout(400);
  await shot("dialog");
  await page.getByRole("button", { name: "Отмена" }).click();

  await page.evaluate(() => (window.device.serialConsole = true));
  await card.getByText("Сначала выключите последовательную USB-консоль").waitFor({ timeout: 8000 });
  assert.equal(await box.isDisabled(), true);
  assert.deepEqual(await saved(), []);
  console.log(
    "PASS: confirmation, adapter choice, device states, serial console conflict, Russian text",
  );
} finally {
  await browser.close();
  await server.close();
}
