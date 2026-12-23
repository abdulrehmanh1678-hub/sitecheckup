// Pictures and a PDF of the demo reports, for the README.
// Usage: node scripts/samples.mjs <reports folder> <output folder>
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { chromium } from "playwright-core";

const [reports, out] = process.argv.slice(2);
const address = (name) => pathToFileURL(resolve(reports, name)).href;

// The top of one part of a page, with some air around it.
async function picture(page, selector, name, maxHeight) {
  const box = await page.locator(selector).evaluate((element) => {
    const { x, y, width, height } = element.getBoundingClientRect();
    return { x: x + scrollX, y: y + scrollY, width, height };
  });
  const air = 32;
  const clip = { x: box.x - air, y: box.y - air, width: box.width + 2 * air, height: Math.min(box.height + 2 * air, maxHeight) };
  await page.screenshot({ path: `${out}/${name}`, fullPage: true, clip });
}

const browser = await chromium.launch({ channel: "chrome" });
try {
  const desk = await browser.newPage({ viewport: { width: 1060, height: 1180 }, deviceScaleFactor: 2 });
  const problems = [];
  desk.on("console", (message) => {
    if (message.type() === "error") problems.push(message.text());
  });

  await desk.goto(address("before.html"));
  await desk.screenshot({ path: `${out}/report.png` });
  await picture(desk, "section[aria-labelledby=links-and-files]", "issues.png", 1000);
  await desk.pdf({ path: `${out}/sample-report.pdf`, format: "A4", printBackground: true });

  await desk.goto(address("progress.html"));
  await picture(desk, "main", "progress.png", 620);

  const phone = await browser.newPage({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
  await phone.goto(address("before.html"));
  const overflow = await phone.evaluate(() => document.documentElement.scrollWidth - innerWidth);
  if (overflow > 0) problems.push(`the report is ${overflow}px wider than a phone screen`);

  if (problems.length > 0) {
    console.error(problems.join("\n"));
    process.exitCode = 1;
  }
} finally {
  await browser.close();
}
