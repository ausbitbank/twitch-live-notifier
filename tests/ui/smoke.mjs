import { chromium } from "playwright";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");

function assert(condition, message) {
  if (!condition) {
    throw new Error(message);
  }
}

async function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const port = server.address().port;
      server.close(() => resolve(port));
    });
  });
}

async function waitForHealth(url, timeoutMs = 30000) {
  const started = Date.now();
  let lastError = null;
  while (Date.now() - started < timeoutMs) {
    try {
      const response = await fetch(url);
      if (response.ok) {
        return;
      }
      lastError = new Error(`health endpoint returned HTTP ${response.status}`);
    } catch (error) {
      lastError = error;
    }
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw lastError || new Error("dashboard did not become healthy");
}

async function main() {
  const workDir = await mkdtemp(path.join(tmpdir(), "twitch-live-ui-"));
  const executable = path.join(workDir, process.platform === "win32" ? "app.exe" : "app");
  const configPath = path.join(workDir, "config.json");
  const port = await freePort();
  const baseURL = `http://127.0.0.1:${port}`;
  let server = null;
  let browser = null;

  try {
    execFileSync("go", ["build", "-trimpath", "-buildvcs=false", "-o", executable, "."], {
      cwd: root,
      stdio: "inherit",
    });

    const channels = Array.from({ length: 60 }, (_, index) => ({
      id: `channel-${index}`,
      login: `streamer${index}`,
      display_name: `Streamer ${index}`,
      enabled: true,
      destinations: [{ webhook_id: "webhook-1" }],
    }));
    await writeFile(configPath, JSON.stringify({
      version: 4,
      channels,
      webhooks: [{
        id: "webhook-1",
        label: "Discord",
        url: "https://discord.com/api/webhooks/1234567890/abcdefghij",
        enabled: true,
      }],
      settings: { poll_seconds: 120, paused: true, theme: "dark" },
    }));

    server = spawn(executable, ["--serve", "--listen", `127.0.0.1:${port}`, "--config", configPath], {
      env: { ...process.env, TWITCH_LIVE_DISABLE_KEYRING: "1" },
      cwd: root,
      stdio: ["ignore", "pipe", "pipe"],
    });
    let serverLog = "";
    server.stdout.on("data", (chunk) => { serverLog += chunk.toString(); });
    server.stderr.on("data", (chunk) => { serverLog += chunk.toString(); });
    server.on("exit", (code) => {
      if (code && code !== 0) {
        console.error(`dashboard exited with ${code}\n${serverLog}`);
      }
    });

    await waitForHealth(`${baseURL}/healthz`);

    browser = await chromium.launch({ headless: true });
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
    await page.goto(baseURL, { waitUntil: "networkidle" });

    assert((await page.title()) === "Twitch Live to Discord", "unexpected dashboard title");
    assert(
      (await page.locator('[data-view="overview"][aria-current="page"]').count()) === 1,
      "overview navigation is not marked as the current page",
    );

    const initialMonitorLabel = (await page.locator("#monitor-toggle").textContent()).trim();
    const toggledMonitorLabel = initialMonitorLabel === "Pause" ? "Resume" : "Pause";
    await page.locator("#monitor-toggle").click();
    await page.waitForFunction(
      (label) => document.querySelector("#monitor-toggle")?.textContent === label,
      toggledMonitorLabel,
    );
    await page.locator("#monitor-toggle").click();
    await page.waitForFunction(
      (label) => document.querySelector("#monitor-toggle")?.textContent === label,
      initialMonitorLabel,
    );

    await page.locator('[data-view="settings"]').click();
    const intervalOption = page.locator('#settings-interval option[value="30"]');
    await intervalOption.waitFor({ state: "attached" });
    assert(
      (await intervalOption.textContent()).trim() === "30 sec",
      "the 30-second check interval is missing or mislabelled",
    );
    const selectTheme = await page.locator("#settings-interval").evaluate((select) => {
      const option = select.options[0];
      return {
        scheme: getComputedStyle(select).colorScheme,
        optionBackground: getComputedStyle(option).backgroundColor,
        optionColor: getComputedStyle(option).color,
      };
    });
    assert(selectTheme.scheme === "dark", `select color-scheme = ${selectTheme.scheme}`);
    assert(
      !/rgba\(0, 0, 0, 0\)|transparent/.test(selectTheme.optionBackground),
      "select options have no explicit background color",
    );
    assert(Boolean(selectTheme.optionColor), "select options have no explicit text color");
    assert(
      (await page.locator('#settings-theme option[value="system"]').count()) === 1,
      "the System theme option is missing",
    );

    await page.locator('[data-view="destinations"]').click();
    const addDestination = page.locator('#top-actions [data-action="add-destination"]');
    await addDestination.click();
    const modal = page.locator('[role="dialog"][aria-modal="true"]');
    await modal.waitFor();
    await page.waitForFunction(() => document.activeElement?.id === "wh-label");

    await page.locator('[data-action="apply-template-preset"][data-preset="minimal"]').click();
    assert(
      (await page.locator("#tpl-content").inputValue()).includes("{streamer}"),
      "the Minimal template preset did not update the message",
    );

    await page.locator("#wh-label").fill("Unsaved dashboard test");
    let acceptDialog = false;
    page.on("dialog", async (dialog) => {
      if (acceptDialog) {
        await dialog.accept();
      } else {
        await dialog.dismiss();
      }
    });

    await page.keyboard.press("Escape");
    await page.waitForTimeout(100);
    assert(await modal.isVisible(), "dismissing the unsaved-changes prompt should keep the modal open");

    acceptDialog = true;
    await page.keyboard.press("Escape");
    await modal.waitFor({ state: "hidden" });
    assert(
      (await page.evaluate(() => document.activeElement?.dataset?.action)) === "add-destination",
      "focus was not restored to the Add destination button",
    );

    await page.locator('[data-view="streamers"]').click();
    await page.locator('[data-action="edit-route-template"]').first().click();
    await modal.waitFor();
    for (const sectionId of [
      "route-template-section",
      "route-filters-section",
      "route-thread-section",
      "route-identity-section",
      "route-buttons-section",
      "route-cleanup-section",
    ]) {
      assert(
        await page.locator(`#${sectionId}`).isVisible(),
        `route override modal is missing the ${sectionId} section`,
      );
    }
    assert(
      (await page.locator("#route-thread-id").inputValue()) === "",
      "route modal did not prefill from the route destination",
    );
    assert(
      (await page.locator("#route-cleanup-mode").inputValue()) === "off",
      "route modal cleanup mode should default to inherit",
    );
    await page.keyboard.press("Escape");
    await modal.waitFor({ state: "hidden" });

    await page.locator('[data-action="toggle-streamer-view"]').click();
    const matrix = page.locator(".matrix-scroll");
    await matrix.waitFor();
    const scrollBefore = await matrix.evaluate((element) => {
      element.scrollTop = Math.floor(element.scrollHeight / 2);
      return element.scrollTop;
    });
    assert(scrollBefore > 0, "routing matrix did not scroll");
    await page.waitForTimeout(5000);
    const scrollAfter = await matrix.evaluate((element) => element.scrollTop);
    assert(
      Math.abs(scrollAfter - scrollBefore) <= 1,
      "routing matrix scroll jumped from " + scrollBefore + " to " + scrollAfter,
    );

    console.log("Dashboard UI smoke passed: shell, quick pause, 30-second interval, system theme, preset, dialog focus, unsaved guard, focus restore, route override sections, routing scroll retention.");
  } finally {
    if (browser) {
      await browser.close();
    }
    if (server) {
      server.kill("SIGTERM");
      await new Promise((resolve) => {
        const timer = setTimeout(resolve, 1000);
        server.once("exit", () => {
          clearTimeout(timer);
          resolve();
        });
      });
    }
    await rm(workDir, { recursive: true, force: true });
  }
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
