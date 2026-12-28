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

test.describe("Paynest redesigned product E2E verification", () => {
  test("marketing homepage, product, developers, pricing, docs, mobile drawer, and obsidian theme load cleanly", async ({
    page,
    isMobile,
  }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(`pageerror: ${err.message}`));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(`console.error: ${msg.text()}`);
    });

    await page.goto("/");
    await expect(page.getByRole("heading", { name: /Move money with clarity\./i })).toBeVisible();
    await expect(page.getByRole("link", { name: /Get started/i }).first()).toBeVisible();

    // Check obsidian body background (#080B12 -> rgb(8, 11, 18))
    const bgColor = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
    expect(bgColor).toBe("rgb(8, 11, 18)");

    if (!isMobile) {
      await page.waitForTimeout(450);
      await page.screenshot({ path: screenshotPath("redesign-hero-top.png"), fullPage: false });
    }

    // Interactive product showcase tab on homepage
    await page.getByRole("tab", { name: /2\. Transfer Saga & Risk Screening/i }).click();
    await expect(page.getByText(/Resilient Multi-Step Orchestration/i)).toBeVisible();

    // Zero horizontal document overflow
    const overflow = await page.evaluate(() => {
      return document.documentElement.scrollWidth - document.documentElement.clientWidth;
    });
    expect(overflow).toBeLessThanOrEqual(2);

    // Zero broken <img> elements
    const brokenImages = await page.evaluate(() =>
      Array.from(document.querySelectorAll("img"))
        .filter((img) => !img.complete || img.naturalWidth === 0)
        .map((img) => img.src),
    );
    expect(brokenImages).toEqual([]);

    await page.screenshot({
      path: screenshotPath(isMobile ? "redesign-landing-mobile.png" : "redesign-landing-desktop.png"),
      fullPage: false,
    });

    if (isMobile) {
      await page.getByRole("button", { name: "Open mobile navigation" }).click();
      await expect(page.getByRole("link", { name: "Product" })).toBeVisible();
      await page.getByRole("link", { name: "Pricing" }).first().click();
      await expect(page).toHaveURL(/\/pricing/);
    } else {
      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Developers" }).click();
      await expect(page).toHaveURL(/\/developers/);
      await expect(page.getByRole("heading", { name: /Build financial experiences without unnecessary complexity/i })).toBeVisible();

      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Docs" }).click();
      await expect(page).toHaveURL(/\/docs/);
      await expect(page.getByRole("heading", { name: /Gateway Overview & Architecture/i })).toBeVisible();

      await page.getByRole("navigation", { name: "Main Navigation" }).getByRole("link", { name: "Pricing" }).click();
      await expect(page).toHaveURL(/\/pricing/);
      await page.getByRole("button", { name: "Monthly billing view" }).click();
      await expect(page.getByText(/Capability Matrix/i)).toBeVisible();

      await page.goto("/product");
      await expect(page.getByRole("heading", { name: /Every financial workflow connected under one architecture/i })).toBeVisible();
    }

    expect(errors).toEqual([]);
  });

  test("authentication login and register forms enforce accessible validation", async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));

    await page.goto("/login");
    await expect(page.getByRole("heading", { name: /Your financial workspace, all in one place\./i })).toBeVisible();
    await page.getByRole("button", { name: /Sign In/i }).click();
    await expect(page.getByText(/Enter a valid work email/i)).toBeVisible();
    await expect(page.getByText(/at least 8 characters/i)).toBeVisible();

    await page.goto("/register");
    await page.getByRole("button", { name: /Create Paynest Account/i }).click();
    await expect(page.getByText(/Full name is required/i)).toBeVisible();
    await expect(page.getByText(/at least 12 characters/i)).toBeVisible();

    await page.getByLabel(/Password \(Argon2id/i).fill("StrongPass!2026");
    await expect(page.getByText(/Strong/i)).toBeVisible();

    expect(errors).toEqual([]);
  });

  test("command center dashboard, charts, sidebar navigation, wallets, and responsive mobile header work cleanly", async ({
    page,
    isMobile,
  }) => {
    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });

    await page.goto("/dashboard");
    await expect(page.getByRole("heading", { name: "Good morning, welcome back." })).toBeVisible();
    await expect(page.getByText("DEMO DATA").first()).toBeVisible();

    const chartCount = await page.locator(".recharts-responsive-container svg").count();
    expect(chartCount).toBeGreaterThanOrEqual(2);

    const overflow = await page.evaluate(() => {
      return document.documentElement.scrollWidth - document.documentElement.clientWidth;
    });
    expect(overflow).toBeLessThanOrEqual(2);

    await page.screenshot({
      path: screenshotPath(isMobile ? "redesign-dashboard-mobile.png" : "redesign-dashboard-desktop.png"),
      fullPage: false,
    });

    if (isMobile) {
      await page.getByRole("button", { name: "Open sidebar navigation" }).click();
    }
    await page.getByRole("link", { name: "Wallets" }).first().click();
    await expect(page).toHaveURL(/\/dashboard\/wallets/);
    await expect(page.getByRole("heading", { name: /Your money, organized\./i })).toBeVisible();

    if (!isMobile) {
      await page.screenshot({ path: screenshotPath("redesign-wallets-desktop.png"), fullPage: false });
    }

    expect(errors).toEqual([]);
  });

  test("canonical modules (customers, invoices, transactions, transfers, FX, developers/webhooks/events, notifications, settings/admin RBAC, standalone checkout)", async ({
    page,
    isMobile,
  }) => {
    test.skip(isMobile, "End-to-end CRUD workflow covered cleanly on desktop; mobile covered by responsive suite");

    const errors: string[] = [];
    page.on("pageerror", (err) => errors.push(err.message));
    page.on("console", (msg) => {
      if (msg.type() === "error") errors.push(msg.text());
    });

    // Customers & Invoices
    await page.goto("/dashboard/customers");
    await expect(page.getByRole("heading", { name: "Customers & Counterparties" })).toBeVisible();
    await page.locator("tbody tr").first().click();
    await expect(page.getByText(/Related Ledger Records/i)).toBeVisible();
    await page.keyboard.press("Escape");

    await page.goto("/dashboard/invoices");
    await expect(page.getByRole("heading", { name: "Invoices & Billing Statements" })).toBeVisible();

    // Transactions filter + detail drawer
    await page.goto("/dashboard/transactions");
    await expect(page.getByRole("heading", { name: "Transactions Explorer" })).toBeVisible();
    await page.getByPlaceholder(/Search TX ID/i).fill("Enterprise");
    await page.locator("tbody tr").first().getByRole("button").click();
    await expect(page.getByRole("heading", { name: "Transaction Ledger Drawer" })).toBeVisible();
    await page.keyboard.press("Escape");

    // Multi-step transfer validation + clearly badged demo result
    await page.goto("/dashboard/transfers");
    await expect(page.getByRole("heading", { name: "Idempotent Transfer Sagas" })).toBeVisible();
    await page.getByRole("button", { name: /Continue to Amount/i }).click();
    await page.getByLabel("Amount").fill("-50");
    await page.getByRole("button", { name: /Review Transfer/i }).click();
    await expect(page.getByText(/Enter a valid positive amount/i)).toBeVisible();

    await page.getByLabel("Amount").fill("125.00");
    await page.getByRole("button", { name: /Review Transfer/i }).click();
    await page.getByRole("button", { name: /Initiate Transfer/i }).click();
    await page.getByRole("button", { name: /Authorize & Execute/i }).click();
    await expect(page.getByText(/Demo transaction completed/i).first()).toBeVisible();

    // FX quote
    await page.goto("/currencies");
    await page.getByRole("combobox", { name: "Select currency" }).first().click();
    await page.getByRole("option", { name: /GBP/i }).click();
    await page.getByRole("button", { name: /Get Expiring Quote/i }).click();
    await expect(page.getByText(/Locked Quote \(/i)).toBeVisible();

    // Webhooks & Events
    await page.goto("/dashboard/developers/webhooks");
    await expect(page.getByRole("heading", { name: /Signed Outbound Webhooks/i })).toBeVisible();
    await page.goto("/dashboard/developers/events");
    await expect(page.getByRole("heading", { name: "Platform Event Stream" })).toBeVisible();

    // Notifications immutable state transition
    await page.goto("/notifications");
    const markReadBtn = page.getByRole("button", { name: /Mark Read/i }).first();
    if (await markReadBtn.isVisible()) {
      const beforeUnread = await page.getByText("Unread", { exact: true }).count();
      await markReadBtn.click();
      await expect(page.getByText("Unread", { exact: true })).toHaveCount(Math.max(0, beforeUnread - 1));
    }

    // Standalone Checkout outside sidebar shell
    await page.goto("/checkout/lnk-1001");
    await expect(page.getByText("Paynest Merchant Demo")).toBeVisible();
    await expect(page.getByRole("navigation", { name: "Dashboard Navigation" })).toHaveCount(0);
    await page.screenshot({ path: screenshotPath("redesign-checkout-desktop.png"), fullPage: false });

    // Settings navigation & role-aware Admin hiding + denial
    await page.goto("/dashboard/settings");
    await expect(page.getByRole("link", { name: "Team & Roles" })).toBeVisible();
    await page.getByRole("combobox", { name: "Demo role switcher" }).click();
    await page.getByRole("option", { name: /user \(Standard operator/i }).click();

    await expect(page.getByRole("navigation", { name: "Dashboard Navigation" }).getByRole("link", { name: "Admin Console" })).toHaveCount(0);
    await page.getByRole("button", { name: /alice@paynest\.demo/i }).click();
    await page.getByRole("menuitem", { name: /Admin Governance/i }).click();
    await expect(page).toHaveURL(/\/admin/);
    await expect(page.getByRole("heading", { name: "Admin / Reviewer Clearance Required" })).toBeVisible();

    expect(errors).toEqual([]);
  });
});
