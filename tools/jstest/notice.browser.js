// The invite notice kv.js shows through ui.js. Run against a fresh local
// server on 28991, in Chromium and in WebKit:
// playwright-cli -s=notice-chrome open && playwright-cli -s=notice-chrome run-code --filename=tools/jstest/notice.browser.js
// playwright-cli -s=notice-webkit open --browser=webkit && playwright-cli -s=notice-webkit run-code --filename=tools/jstest/notice.browser.js
async page => {
  const base = 'http://localhost:28991'
  await page.goto(base + '/health')
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  const out = await page.evaluate(async base => {
    const sleep = ms => new Promise(r => setTimeout(r, ms))
    document.documentElement.innerHTML = '<head><style>body { margin: 0; font: 20px Georgia } * { z-index: 5 } .bar { position: fixed; bottom: 0; left: 0; right: 0; height: 3em; z-index: 99999; background: red }</style></head><body><main style="height: 50vh">page</main><div class="bar"></div></body>'
    const box = () => JSON.stringify(document.querySelector('main').getBoundingClientRect())
    const before = box()
    const { visitor, kv } = await import(base + '/kv.js')
    const { space } = await visitor({ server: base, keyName: 'owner' }).createSpace()
    const owner = kv(space, { server: base, keyName: 'owner' })
    await owner.open({ invite: null })
    const once = (await owner.invites.create({ uses: 1 })).invite
    const as = name => kv(space, { server: base, keyName: name })
    const el = () => document.querySelector('cubby-notice')
    const text = () => el() ? el().shadowRoot.querySelector('.box').textContent : null
    const r = {}

    // Redeemed: nothing by default.
    let me = await as('anna').open({ invite: once })
    await sleep(400)
    r.redeemed = [me.invite.status, text()]

    // A member opening a link that doesn't work: nothing, they're in.
    me = await as('anna').open({ invite: once.slice(0, -2) + 'zz' })
    await sleep(400)
    r.member = [me.invite.status, text()]

    // notice: false
    me = await as('stranger').open({ invite: once, notice: false })
    await sleep(400)
    r.off = [me.invite.reason, text()]

    // Default: used up, stays, top layer, layout untouched.
    me = await as('stranger').open({ invite: once })
    for (let i = 0; i < 50 && !el(); i++) await sleep(20)
    await sleep(50)
    const n = el()
    const rect = n.shadowRoot.querySelector('.box').getBoundingClientRect()
    r.shown = {
      reason: me.invite.reason, text: text(),
      top: n.matches(':popover-open'),
      // The topmost element at the notice's centre is the notice, over a z-index 99999 bar.
      onTop: document.elementFromPoint(rect.x + rect.width / 2, rect.bottom - 5) === n,
      font: getComputedStyle(n.shadowRoot.querySelector('.box')).fontFamily,
      sameLayout: box() === before,
      inBody: n.parentElement === document.body,
    }
    await sleep(300)
    n.shadowRoot.querySelector('button').click()
    r.closed = el() === null

    // The hook's own wording, also for success.
    me = await as('stranger').open({ invite: once, notice: n => ({ title: 'Link kasutatud', text: n.reason }) })
    for (let i = 0; i < 50 && !el(); i++) await sleep(20)
    r.custom = text()
    el()?.shadowRoot.querySelector('button').click()
    const fresh = (await owner.invites.create()).invite
    me = await as('ben').open({ invite: fresh, notice: () => ({ title: 'Welcome' }) })
    for (let i = 0; i < 50 && !el(); i++) await sleep(20)
    r.welcome = text()
    return r
  }, base)
  const want = {
    redeemed: '["redeemed",null]',
    member: '["invalid",null]',
    off: '["used_up",null]',
  }
  for (const [k, v] of Object.entries(want)) if (JSON.stringify(out[k]) !== v) throw Error(k + ' ' + JSON.stringify(out[k]))
  const s = out.shown
  if (s.reason !== 'used_up' || !s.text.includes('already been used') || !s.top || !s.onTop || !s.font.includes('Georgia') || !s.sameLayout || !s.inBody) throw Error('shown ' + JSON.stringify(s))
  if (!out.closed) throw Error('close')
  if (out.custom !== 'Link kasutatudused_up×') throw Error('custom ' + out.custom)
  if (out.welcome !== 'Welcome×') throw Error('welcome ' + out.welcome)
  if (errors.length) throw Error(errors.join('; '))
  return 'notice OK'
}
