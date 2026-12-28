import fs from "node:fs";
import path from "node:path";
import { expect, test } from "@playwright/test";

const SCREENSHOT_DIR =
  process.env.PAYNEST_SCREENSHOT_DIR ||
  "C:/Users/Archit Gupta/.gemini/antigravity/brain/23c05a70-de0e-467f-bedf-dbf94cdebcde/scratch/screenshots";

function screenshotPath(name: string): string {
  fs.mkdirSync(SCREENSHOT_DIR, { recursive: true });
  return path.join(SCREENSHOT_DIR, name);
}

test.describe("Paynest full product & UI verification", () => {
  test("marketing landing page, navbar links, mobile menu, and dark styling load cleanly", async ({
    page,
    isMobile,
  }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(`pageerror: ${err.message}`));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(`console.error: ${msg.text()}`);
    });

    await page.goto("/");
    await expect(page.getByRole("heading", { name: /Move Money\./i })).toBeVisible();
    await expect(page.getByRole("link", { name: /Get Started/i }).first()).toBeVisible();

    // Check body background is dark midnight navy (#070B18 -> rgb(7, 11, 24))
    const bgColor = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
    expect(bgColor).toBe("rgb(7, 11, 24)");

    // Check zero horizontal document overflow
    const overflow = await page.evaluate(() => {
      return document.documentElement.scrollWidth - document.documentElement.clientWidth;
    });
    expect(overflow).toBeLessThanOrEqual(2);

    // Verify no broken <img> elements
    const brokenImages = await page.evaluate(() =>
      Array.from(document.querySelectorAll("img"))
        .filter((img) => !img.complete || img.naturalWidth === 0)
        .map((img) => img.src),
    );
    expect(brokenImages).toEqual([]);

    await page.screenshot({
      path: screenshotPath(isMobile ? "landing-mobile.png" : "landing-desktop.png"),
      fullPage: false,
    });

    if (isMobile) {
      await page.getByRole("button", { name: "Open mobile navigation" }).click();
      await expect(page.getByRole("link", { name: "Product & Capabilities" })).toBeVisible();
      await page.getByRole("link", { name: "Pricing" }).first().click();
      await expect(page).toHaveURL(/\/pricing/);
    } else {
      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Pricing" }).click();
      await expect(page).toHaveURL(/\/pricing/);
      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Developers" }).click();
      await expect(page).toHaveURL(/\/docs/);
      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Resources" }).click();
      await expect(page).toHaveURL(/\/security/);
    }

    expect(errors).toEqual([]);
  });

  test("authentication login and signup forms enforce client-side Zod validation", async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));

    await page.goto("/login");
    await page.getByRole("button", { name: /Sign in/i }).click();
    await expect(page.getByText(/Enter a valid work email/i)).toBeVisible();
    await expect(page.getByText(/at least 8 characters/i)).toBeVisible();

    await page.goto("/signup");
    await page.getByRole("button", { name: /Create Paynest Account/i }).click();
    await expect(page.getByText(/Full name is required/i)).toBeVisible();
    await expect(page.getByText(/at least 12 characters/i)).toBeVisible();

    // Password strength indicator responds cleanly
    await page.getByLabel(/Password \(Argon2id/i).fill("StrongPass!2026");
    await expect(page.getByText(/Strong/i)).toBeVisible();

    expect(errors).toEqual([]);
  });

  test("dashboard overview, charts, sidebar, and responsive layout render accurately", async ({
    page,
    isMobile,
  }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });

    await page.goto("/dashboard");
    await expect(page.getByRole("heading", { name: "Financial Command Center" })).toBeVisible();
    await expect(page.getByText("DEMO DATA").first()).toBeVisible();

    // Recharts SVG surfaces exist with positive dimensions
    const chartCount = await page.locator(".recharts-responsive-container svg").count();
    expect(chartCount).toBeGreaterThanOrEqual(2);

    const overflow = await page.evaluate(() => {
      return document.documentElement.scrollWidth - document.documentElement.clientWidth;
    });
    expect(overflow).toBeLessThanOrEqual(2);

    await page.screenshot({
      path: screenshotPath(isMobile ? "dashboard-mobile.png" : "dashboard-desktop.png"),
      fullPage: false,
    });

    // Navigate via sidebar (or mobile drawer) to Wallet
    if (isMobile) {
      await page.getByRole("button", { name: "Open sidebar navigation" }).click();
    }
    await page.getByRole("link", { name: "Wallet" }).first().click();
    await expect(page).toHaveURL(/\/wallet/);
    await expect(page.getByRole("heading", { name: /Wallets & Double-Entry Ledger/i })).toBeVisible();

    if (!isMobile) {
      await page.screenshot({ path: screenshotPath("wallet-desktop.png"), fullPage: false });
    }

    expect(errors).toEqual([]);
  });

  test("transactions filter, ledger detail drawer, transfers wizard, FX quote, webhooks, notifications, and admin role check", async ({
    page,
    isMobile,
  }) => {
    test.skip(isMobile, "End-to-end CRUD workflow covered once on desktop; mobile covered by responsive tests");

    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });

    // 1. Transactions filter + detail drawer
    await page.goto("/transactions");
    await expect(page.getByRole("heading", { name: "Transactions Explorer" })).toBeVisible();
    const searchInput = page.getByPlaceholder(/Search TX ID/i);
    await searchInput.fill("Enterprise");
    const firstActionBtn = page.locator("tbody tr").first().getByRole("button");
    await firstActionBtn.click();
    await expect(page.getByRole("heading", { name: "Transaction Ledger Drawer" })).toBeVisible();
    await page.screenshot({ path: screenshotPath("transactions-desktop.png"), fullPage: false });
    await page.keyboard.press("Escape");

    // 2. Multi-step transfer form validation & clearly labeled demo completion
    await page.goto("/transfers");
    await expect(page.getByRole("heading", { name: "Idempotent Transfer Sagas" })).toBeVisible();
    await page.getByRole("button", { name: /Continue to Amount/i }).click();
    await page.getByLabel("Amount").fill("-50");
    await page.getByRole("button", { name: /Review Transfer/i }).click();
    await expect(page.getByText(/Enter a valid positive amount/i)).toBeVisible();

    await page.getByLabel("Amount").fill("125.00");
    await page.getByRole("button", { name: /Review Transfer/i }).click();
    await expect(page.getByRole("heading", { name: /Step 3: Review/i })).toBeVisible();
    await page.getByRole("button", { name: /Initiate Transfer/i }).click();
    await page.getByRole("button", { name: /Authorize & Execute/i }).click();
    await expect(page.getByText(/Demo transaction completed/i).first()).toBeVisible();
    await page.screenshot({ path: screenshotPath("transfers-desktop.png"), fullPage: false });

    // 3. Currencies & FX calculator + CurrencySelector interaction
    await page.goto("/currencies");
    await expect(page.getByRole("heading", { name: /Multi-Currency & FX Conversions/i })).toBeVisible();
    await page.getByRole("combobox", { name: "Select currency" }).first().click();
    await page.getByRole("option", { name: /GBP/i }).click();
    await page.getByRole("button", { name: /Get Expiring Quote/i }).click();
    await expect(page.getByText(/Locked Quote \(/i)).toBeVisible();
    await expect(page.getByText(/\d+s left/i)).toBeVisible();

    // 4. Webhooks page
    await page.goto("/webhooks");
    await expect(page.getByRole("heading", { name: /Signed Outbound Webhooks/i })).toBeVisible();
    await expect(page.getByText("Delivery Log & Exponential Retries")).toBeVisible();

    // 5. Notifications interaction
    await page.goto("/notifications");
    await expect(page.getByRole("heading", { name: "Notification Center" })).toBeVisible();
    const markReadBtn = page.getByRole("button", { name: /Mark Read/i }).first();
    if (await markReadBtn.isVisible()) {
      const beforeUnread = await page.getByText("Unread", { exact: true }).count();
      await markReadBtn.click();
      await expect(page.getByText("Unread", { exact: true })).toHaveCount(Math.max(0, beforeUnread - 1));
    }

    // 6. Settings navigation + role-aware Admin access denial
    await page.goto("/settings");
    await expect(page.getByRole("heading", { name: "Workspace Settings" })).toBeVisible();
    await page.getByRole("tab", { name: "Preferences" }).click();
    await page.getByRole("combobox", { name: "Demo role switcher" }).click();
    await page.getByRole("option", { name: /user \(Standard operator/i }).click();

    // Navigate via client sidebar link so Zustand demoRole persists
    await page.getByRole("link", { name: "Admin Console" }).click();
    await expect(page).toHaveURL(/\/admin/);
    await expect(page.getByRole("heading", { name: "Admin / Reviewer Clearance Required" })).toBeVisible();

    expect(errors).toEqual([]);
  });
});
