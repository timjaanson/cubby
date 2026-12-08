// A deployed site in a real browser: relative assets load, and kv() with no
// space opens the site's own space. Needs a local server on 28991 with
// [server] create = "anyone", and a site deployed from a folder with
//   index.html: <p id="out">loading</p><script type="module" src="./app.js"></script>
//   app.js:     import { kv } from "../../kv.js"; const db = kv()
//               await db.shared.set("hello", "from " + location.pathname)
//               out.textContent = db.space + " | " + (await db.shared.get("hello")).value
// in a space with --anyone all; put its name in SPACE below with sed.
// playwright-cli -s=site open && playwright-cli -s=site run-code --filename=tools/jstest/site.browser.js
async page => {
  const base = 'http://localhost:28991', space = 'SPACE'
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  const res = await page.goto(base + '/s/' + space)  // no slash: redirected
  await page.waitForFunction(() => document.querySelector('#out')?.textContent !== 'loading', null, { timeout: 10000 })
  const out = await page.textContent('#out')
  const color = await page.evaluate(() => getComputedStyle(document.querySelector('#out')).color)
  const want = space + ' | from /s/' + space + '/'
  if (out !== want || color !== 'rgb(0, 128, 0)' || errors.length || !page.url().endsWith('/s/' + space + '/'))
    throw new Error(JSON.stringify({ out, want, color, errors, url: page.url() }))
  return 'site ok: ' + out
}
