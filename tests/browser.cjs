// Run through smoke.py with ACORN_ROOM_PLAYWRIGHT and ACORN_ROOM_CHROMIUM set.
const { readFileSync } = require("node:fs");
const { chromium } = require(process.env.ACORN_ROOM_PLAYWRIGHT);

(async () => {
  const { url, keys } = JSON.parse(readFileSync(0, "utf8"));
  const browser = await chromium.launch({ executablePath: process.env.ACORN_ROOM_CHROMIUM });
  try {
    const pages = [];
    for (const [index, name] of ["Alice", "Bob"].entries()) {
      const context = await browser.newContext();
      const page = await context.newPage();
      await page.goto(`${url}/#${keys[index]}`);
      await page.getByRole("status").filter({ hasText: `Joined as ${name}` }).waitFor();
      await page.getByText("Reply for Alice", { exact: true }).waitFor();
      await page.getByText("Reply for Bob", { exact: true }).waitFor();
      if (new URL(page.url()).hash) throw new Error("Invite secret remained in the address bar");
      pages.push(page);
    }
    await pages[0].getByRole("textbox", { name: "Message" }).fill("<script>literal text</script>");
    await pages[0].getByRole("button", { name: "Send message" }).click();
    await pages[1].getByText("<script>literal text</script>", { exact: true }).waitFor();
    await pages[1].getByRole("button", { name: "Leave room" }).click();
    await pages[1].getByText("You left the room.", { exact: false }).waitFor();
    console.log("Passed: separate browser sessions, private invites, shared delivery, escaped message text, sign-out.");
  } finally {
    await browser.close();
  }
})().catch((error) => { console.error(error.message); process.exitCode = 1; });
