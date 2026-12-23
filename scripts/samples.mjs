// Pictures and a PDF of the demo reports, for the README.
// Usage: node scripts/samples.mjs <reports folder> <output folder>
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium } from "playwright-core";

const [reports, out] = process.argv.slice(2);
const address = (name) => pathToFileURL(resolve(reports, name)).href;

const browser = await chromium.launch({ channel: "chrome" });
try {
  const desk = await browser.newPage({ viewport: { width: 1060, height: 1180 }, deviceScaleFactor: 2 });
  const problems = [];
  desk.on("console", (message) => {
    if (message.type() === "error") problems.push(message.text());
  });

  await desk.goto(address("before.html"));
  await desk.screenshot({ path: `${out}/report.png` });
  await desk.locator("article.issue", { has: desk.locator("#broken-link") }).scrollIntoViewIfNeeded();
  await desk.locator("section[aria-labelledby=links-and-files]").screenshot({ path: `${out}/issues.png` });
  await desk.pdf({ path: `${out}/sample-report.pdf`, format: "A4", printBackground: true });

  await desk.goto(address("progress.html"));
  await desk.locator(".sheet").screenshot({ path: `${out}/progress.png` });

  const phone = await browser.newPage({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
  await phone.goto(address("before.html"));
  const overflow = await phone.evaluate(() => document.documentElement.scrollWidth - innerWidth);
  if (overflow > 0) problems.push(`the report is ${overflow}px wider than a phone screen`);
  await phone.screenshot({ path: `${out}/phone.png` });

  if (problems.length > 0) {
    console.error(problems.join("\n"));
    process.exitCode = 1;
  }
} finally {
  await browser.close();
}
