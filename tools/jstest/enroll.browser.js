// A server where only invited people start spaces, in a browser: a new
// browser's createSpace() is refused with a notice, #enroll= lets the same
// visitor start spaces, and the share panel's "Link a device" link makes
// another browser that visitor. Run against a fresh local server on 28991
// with the default create = "invited", the code put in:
// code=$(cubby admin enroll --data DIR) && sed "s/ENROLL_CODE/$code/" tools/jstest/enroll.browser.js > /tmp/enroll.js
// playwright-cli -s=enroll open && playwright-cli -s=enroll run-code --filename=/tmp/enroll.js
async page => {
  const base = 'http://localhost:28991'
  const code = 'ENROLL_CODE'
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  // A page on the server's own origin (Chrome's Local Network Access).
  await page.goto(base + '/health')
  const refused = await page.evaluate(async base => {
    const { visitor } = await import(base + '/kv.js')
    try { await visitor({ server: base, keyName: 'enroll-check' }).createSpace(); return 'created' } catch (e) { return e.code }
  }, base)
  if (refused !== 'create_not_allowed') throw Error('a new browser started a space: ' + refused)
  await page.locator('cubby-notice').waitFor()
  const notice = await page.evaluate(() => document.querySelector('cubby-notice').shadowRoot.querySelector('.title').textContent)
  if (!/can't start a space here yet/.test(notice)) throw Error('notice ' + notice)

  // The enrollment link: kv.js takes the code from the address and upgrades
  // the guest this browser already is.
  await page.goto(base + '/health#enroll=' + code)
  const space = await page.evaluate(async base => {
    const { visitor } = await import(base + '/kv.js')
    const out = await visitor({ server: base, keyName: 'enroll-check' }).createSpace({ prefix: 'check' })
    if (location.hash) throw Error('code left in the address: ' + location.hash)
    return out.space
  }, base)

  // The share panel's device link.
  await page.evaluate(async ({ base, space }) => {
    document.documentElement.innerHTML = '<body></body>'
    await import(base + '/share.js')
    const el = document.createElement('cubby-share')
    el.setAttribute('server', base)
    el.setAttribute('space', space)
    document.body.append(el)
  }, { base, space })
  // share.js uses the default key name, so this page's own visitor is a
  // second one: make it an owner through an invite from the first.
  const invite = await page.evaluate(async ({ base, space }) => {
    const { kv } = await import(base + '/kv.js')
    return (await kv(space, { server: base, keyName: 'enroll-check' }).invites.create({ access: 'owner', uses: 1 })).invite
  }, { base, space })
  const owner = await page.evaluate(async ({ base, space, invite }) => {
    const { kv } = await import(base + '/kv.js')
    const me = await kv(space, { server: base }).open({ invite })
    document.querySelector('cubby-share').refresh()
    return me.access
  }, { base, space, invite })
  if (owner !== 'owner') throw Error('owner invite gave ' + owner)
  await page.getByRole('button', { name: 'Share', exact: true }).click()
  await page.getByRole('button', { name: 'Link a device', exact: true }).click()
  const link = await page.getByRole('textbox', { name: 'Device link' }).inputValue()
  if (!/#pair=[0-9A-Z]{10}$/.test(link)) throw Error('device link ' + link)

  // Another device (a fresh key name in a second tab) opens the link and is
  // that visitor, owner of the space, without an invite.
  const p2 = await page.context().newPage()
  p2.on('pageerror', error => errors.push(error.message))
  await p2.goto(link)
  const other = await p2.evaluate(async ({ base, space }) => {
    const { kv } = await import(base + '/kv.js')
    const me = await kv(space, { server: base, keyName: 'second-device' }).open()
    return { access: me.access, hash: location.hash }
  }, { base, space })
  if (other.access !== 'owner' || other.hash) throw Error('second device ' + JSON.stringify(other))
  await page.getByText(/^Linked /).waitFor()
  await p2.close()
  if (errors.length) throw Error('page errors: ' + errors.join('; '))
  return { refused, notice, linked: 'passed' }
}
