// cubby share panel. A custom element that gives a space's owners invite
// links, a QR code, the member list with each person's level, who can see
// the space, a link that opens the page as you on another device, and a
// backup key for getting back in. Members who may invite get
// invite links; other members can see a "shared with you" line; everyone else
// sees nothing.
//
//   <script type="module" src="https://kv.example.com/share.js"></script>
//   <cubby-share space="family-cedar-pilot-mango-frost" members></cubby-share>
//
// access="read" (or "post") picks the level new links start at, for a page
// whose links are mostly view-only. The person can still change it.
//
// After createSpace(), call el.showBackup() to open the panel at the backup
// key step, so the person can save a way back in.
//
// Headless: import { qrSvg } from ".../share.js" for an SVG QR code of any text.

import { kv, visitor } from "./kv.js"

// ---------- QR code: byte mode, error correction M, versions 1 to 40 ----------

// Error correction codewords per block and number of blocks, level M.
const ECC_PER_BLOCK = [0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28]
const ECC_BLOCKS = [0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49]

function rawModules(ver) {
  let n = (16 * ver + 128) * ver + 64
  if (ver >= 2) {
    const align = Math.floor(ver / 7) + 2
    n -= (25 * align - 10) * align - 55
    if (ver >= 7) n -= 36
  }
  return n
}
const dataCodewords = ver => Math.floor(rawModules(ver) / 8) - ECC_PER_BLOCK[ver] * ECC_BLOCKS[ver]

function gfMul(x, y) {
  let z = 0
  for (let i = 7; i >= 0; i--) {
    z = (z << 1) ^ ((z >>> 7) * 0x11d)
    z ^= ((y >>> i) & 1) * x
  }
  return z
}

function rsDivisor(degree) {
  const r = new Array(degree).fill(0)
  r[degree - 1] = 1
  let root = 1
  for (let i = 0; i < degree; i++) {
    for (let j = 0; j < r.length; j++) {
      r[j] = gfMul(r[j], root)
      if (j + 1 < r.length) r[j] ^= r[j + 1]
    }
    root = gfMul(root, 2)
  }
  return r
}

function rsRemainder(data, div) {
  const r = new Array(div.length).fill(0)
  for (const b of data) {
    const f = b ^ r.shift()
    r.push(0)
    div.forEach((c, i) => { r[i] ^= gfMul(c, f) })
  }
  return r
}

function alignPositions(ver, size) {
  if (ver === 1) return []
  const n = Math.floor(ver / 7) + 2
  const step = ver === 32 ? 26 : Math.ceil((ver * 4 + 4) / (n * 2 - 2)) * 2
  const out = [6]
  for (let p = size - 7; out.length < n; p -= step) out.splice(1, 0, p)
  return out
}

// Returns a square matrix of booleans, true for dark.
export function qrMatrix(text) {
  const bytes = new TextEncoder().encode(text)
  let ver = 1
  for (; ver <= 40; ver++) {
    const bits = 4 + (ver < 10 ? 8 : 16) + bytes.length * 8
    if (bits <= dataCodewords(ver) * 8) break
  }
  if (ver > 40) throw new Error("Too long for a QR code")
  const size = ver * 4 + 17

  // Data bits, terminator, padding.
  const bits = []
  const put = (v, n) => { for (let i = n - 1; i >= 0; i--) bits.push((v >>> i) & 1) }
  put(4, 4)
  put(bytes.length, ver < 10 ? 8 : 16)
  for (const b of bytes) put(b, 8)
  const cap = dataCodewords(ver) * 8
  put(0, Math.min(4, cap - bits.length))
  put(0, (8 - bits.length % 8) % 8)
  for (let pad = 0xec; bits.length < cap; pad ^= 0xec ^ 0x11) put(pad, 8)
  const data = []
  for (let i = 0; i < bits.length; i += 8) data.push(bits.slice(i, i + 8).reduce((a, b) => (a << 1) | b, 0))

  // Blocks with error correction, interleaved.
  const nb = ECC_BLOCKS[ver], eccLen = ECC_PER_BLOCK[ver]
  const raw = Math.floor(rawModules(ver) / 8)
  const nShort = nb - raw % nb, shortLen = Math.floor(raw / nb)
  const div = rsDivisor(eccLen)
  const blocks = []
  for (let i = 0, k = 0; i < nb; i++) {
    const d = data.slice(k, k + shortLen - eccLen + (i < nShort ? 0 : 1))
    k += d.length
    const ecc = rsRemainder(d, div)
    if (i < nShort) d.push(0)
    blocks.push(d.concat(ecc))
  }
  const words = []
  for (let i = 0; i < blocks[0].length; i++) {
    blocks.forEach((b, j) => { if (i !== shortLen - eccLen || j >= nShort) words.push(b[i]) })
  }

  // Function patterns.
  const m = Array.from({ length: size }, () => new Array(size).fill(false))
  const fn = Array.from({ length: size }, () => new Array(size).fill(false))
  const set = (x, y, dark) => { m[y][x] = dark; fn[y][x] = true }
  for (let i = 0; i < size; i++) { set(6, i, i % 2 === 0); set(i, 6, i % 2 === 0) }
  for (const [cx, cy] of [[3, 3], [size - 4, 3], [3, size - 4]]) {
    for (let dy = -4; dy <= 4; dy++) for (let dx = -4; dx <= 4; dx++) {
      const x = cx + dx, y = cy + dy, d = Math.max(Math.abs(dx), Math.abs(dy))
      if (x >= 0 && x < size && y >= 0 && y < size) set(x, y, d !== 2 && d !== 4)
    }
  }
  const al = alignPositions(ver, size), last = al.length - 1
  al.forEach((ax, i) => al.forEach((ay, j) => {
    if ((i === 0 && j === 0) || (i === 0 && j === last) || (i === last && j === 0)) return
    for (let dy = -2; dy <= 2; dy++) for (let dx = -2; dx <= 2; dx++) set(ax + dx, ay + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1)
  }))
  const formatBits = mask => {
    const d = mask // level M is 00
    let r = d
    for (let i = 0; i < 10; i++) r = (r << 1) ^ ((r >>> 9) * 0x537)
    const b = ((d << 10) | r) ^ 0x5412
    const bit = i => ((b >>> i) & 1) === 1
    for (let i = 0; i <= 5; i++) set(8, i, bit(i))
    set(8, 7, bit(6)); set(8, 8, bit(7)); set(7, 8, bit(8))
    for (let i = 9; i < 15; i++) set(14 - i, 8, bit(i))
    for (let i = 0; i < 8; i++) set(size - 1 - i, 8, bit(i))
    for (let i = 8; i < 15; i++) set(8, size - 15 + i, bit(i))
    set(8, size - 8, true)
  }
  formatBits(0)
  if (ver >= 7) {
    let r = ver
    for (let i = 0; i < 12; i++) r = (r << 1) ^ ((r >>> 11) * 0x1f25)
    const b = (ver << 12) | r
    for (let i = 0; i < 18; i++) {
      const dark = ((b >>> i) & 1) === 1, a = size - 11 + i % 3, c = Math.floor(i / 3)
      set(a, c, dark); set(c, a, dark)
    }
  }

  // Codewords in the zigzag.
  let i = 0
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let v = 0; v < size; v++) for (let j = 0; j < 2; j++) {
      const x = right - j, up = ((right + 1) & 2) === 0, y = up ? size - 1 - v : v
      if (!fn[y][x] && i < words.length * 8) { m[y][x] = ((words[i >>> 3] >>> (7 - (i & 7))) & 1) === 1; i++ }
    }
  }

  // The mask with the lowest penalty: runs, 2x2 blocks and balance.
  const masks = [
    (x, y) => (x + y) % 2 === 0, (x, y) => y % 2 === 0, x => x % 3 === 0, (x, y) => (x + y) % 3 === 0,
    (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0, (x, y) => (x * y) % 2 + (x * y) % 3 === 0,
    (x, y) => ((x * y) % 2 + (x * y) % 3) % 2 === 0, (x, y) => ((x + y) % 2 + (x * y) % 3) % 2 === 0,
  ]
  const applyMask = k => {
    for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) if (!fn[y][x] && masks[k](x, y)) m[y][x] = !m[y][x]
  }
  const penalty = () => {
    let p = 0, dark = 0
    for (let a = 0; a < size; a++) {
      for (const get of [b => m[a][b], b => m[b][a]]) {
        let run = 1
        for (let b = 1; b < size; b++) {
          if (get(b) === get(b - 1)) { run++; if (run === 5) p += 3; else if (run > 5) p++ } else run = 1
        }
      }
    }
    for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) {
      if (m[y][x]) dark++
      if (x < size - 1 && y < size - 1 && m[y][x] === m[y][x + 1] && m[y][x] === m[y + 1][x] && m[y][x] === m[y + 1][x + 1]) p += 3
    }
    return p + Math.floor(Math.abs(dark * 20 - size * size * 10) / (size * size)) * 10
  }
  let best = 0, bestP = Infinity
  for (let k = 0; k < 8; k++) {
    applyMask(k); formatBits(k)
    const p = penalty()
    if (p < bestP) { best = k; bestP = p }
    applyMask(k)
  }
  applyMask(best); formatBits(best)
  return m
}

// qrSvg returns SVG markup for text, with a 4-module quiet zone.
export function qrSvg(text, { border = 4, dark = "#000", light = "#fff" } = {}) {
  const m = qrMatrix(text), n = m.length + border * 2
  let d = ""
  m.forEach((row, y) => row.forEach((on, x) => { if (on) d += `M${x + border},${y + border}h1v1h-1z` }))
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${n} ${n}" shape-rendering="crispEdges" role="img" aria-label="QR code">` +
    `<rect width="${n}" height="${n}" fill="${light}"/><path d="${d}" fill="${dark}"/></svg>`
}

// ---------- the panel ----------

const DAY = 24 * 3600 * 1000

function h(tag, props = {}, ...kids) {
  const el = document.createElement(tag)
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v)
    else if (k === "part" || k.startsWith("aria-") || k === "for") el.setAttribute(k, v)
    else el[k] = v
  }
  el.append(...kids.flat().filter(c => c !== null && c !== undefined && c !== false))
  return el
}

const when = ms => ms ? new Date(ms).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }) : "never"
const ago = ms => {
  if (!ms) return "not yet"
  const d = Math.round((Date.now() - ms) / DAY)
  return d < 1 ? "today" : d === 1 ? "yesterday" : `${d} days ago`
}

const ANYONE = [
  ["none", "Only people you invite", "Nobody else can see this exists."],
  ["read", "Anyone can look, invited people change it", "Anyone who has the address can read everything here."],
  ["post", "Anyone can look and add their own", "Anyone who has the address can read everything here and add their own entries, like a vote or a message."],
  ["all", "Anyone can look and change it", "Anyone who has the address can read and change everything here."],
]

// What each level means to the person choosing it.
const LEVELS = ["read", "post", "all", "owner"]
const LEVEL_NAMES = { read: "Can look", post: "Can add their own", all: "Can change everything", owner: "Owner" }

const CSS = `
:host { display: inline-block; font: inherit; color: inherit; --a: var(--cubby-accent, #2a6df4); --r: var(--cubby-radius, 8px); }
button, a.button { font: inherit; border: 1px solid currentColor; border-radius: var(--r); background: none; color: inherit; padding: .35em .8em; cursor: pointer; text-decoration: none; }
button.main { background: var(--a); border-color: var(--a); color: #fff; }
button:disabled { opacity: .5; cursor: default; }
dialog { font: inherit; color: CanvasText; background: Canvas; border: 1px solid #8884; border-radius: var(--r); padding: 1.2em 1.4em; width: min(30em, 92vw); max-height: 90vh; overflow: auto; }
dialog::backdrop { background: #0006; }
h2 { font-size: 1.15em; margin: 0 0 .6em; }
h3 { font-size: 1em; margin: 1.4em 0 .5em; }
p, li { margin: .3em 0; }
.row { display: flex; gap: .5em; flex-wrap: wrap; align-items: center; margin: .5em 0; }
input[type=text], input[type=number], select { font: inherit; padding: .35em .5em; border: 1px solid #8886; border-radius: var(--r); background: none; color: inherit; }
input.link { width: 100%; box-sizing: border-box; font-size: .85em; }
.qr { width: 11em; margin: .5em 0; }
.qr svg { width: 100%; height: auto; display: block; }
.muted { opacity: .7; font-size: .9em; }
ul { padding: 0; list-style: none; }
li { display: flex; justify-content: space-between; gap: .5em; align-items: center; padding: .3em 0; border-top: 1px solid #8883; }
label.choice { display: block; margin: .4em 0; }
.key { font-family: ui-monospace, monospace; font-size: .85em; word-break: break-all; padding: .5em; border: 1px dashed #8888; border-radius: var(--r); width: 100%; box-sizing: border-box; background: none; color: inherit; resize: vertical; }
.close { float: right; border: none; font-size: 1.3em; padding: 0 .3em; }
.shared { opacity: .7; font-size: .9em; }
`

// Outside a browser (a worker, Node) the module still loads, for qrSvg.
const Base = typeof HTMLElement === "undefined" ? class {} : HTMLElement

class CubbyShare extends Base {
  static observedAttributes = ["space", "server", "base", "members", "open", "access"]

  constructor() {
    super()
    this.attachShadow({ mode: "open" })
    this._access = null
    this._backupFirst = false
  }

  // Open the panel at the backup key step.
  showBackup() {
    this._backupFirst = true
    return this._load()
  }

  connectedCallback() { this._load() }
  attributeChangedCallback() { if (this.isConnected) this._load() }

  // Call after the page redeemed an invite or changed something itself.
  refresh() { return this._load() }

  get _db() {
    const space = this.getAttribute("space")
    if (!space) return null
    const server = this.getAttribute("server") || undefined
    return kv(space, server ? { server } : {})
  }

  async _load() {
    const generation = this._generation = (this._generation || 0) + 1
    const db = this._db
    const root = this.shadowRoot
    if (!db) { root.replaceChildren(); return }
    let a
    try { a = await db.open({ invite: null }) } catch { a = null }
    if (generation !== this._generation) return
    this._access = a
    const style = h("style", {}, CSS)
    if (a?.access === "owner" || a?.canInvite) {
      root.replaceChildren(style, h("button", { part: "button", className: "main", onclick: () => this._show("invite") }, "Share"))
      if (this._backupFirst || this.hasAttribute("open")) this._show(this._backupFirst ? "backup" : "invite")
    } else if (a?.can("read") && a.settings?.anyone !== a.access && this.hasAttribute("members")) {
      root.replaceChildren(style, h("span", { className: "shared", part: "button" }, "Shared with you by the owner"))
    } else {
      root.replaceChildren(style)
    }
  }

  _changed() { this.dispatchEvent(new CustomEvent("cubby-change", { bubbles: true, composed: true })) }

  async _show(focus) {
    if (this._backupFirst) focus = "backup"
    this._backupFirst = false
    const db = this._db
    this.shadowRoot.querySelector("dialog")?.remove()
    const dlg = h("dialog", { part: "panel", "aria-label": "Share" })
    dlg.addEventListener("close", () => dlg.remove())
    this.shadowRoot.append(dlg)
    const render = async () => {
      // Owners manage everything; members invite and see their own open invites.
      const a = await db.open({ invite: null })
      const owner = a.access === "owner"
      const [invites, members] = await Promise.all([db.invites.list(), owner ? db.members.list() : []])
      dlg.replaceChildren(...[
        h("button", { className: "close", "aria-label": "Close", onclick: () => dlg.close() }, "×"),
        h("h2", {}, "Share"),
        focus === "backup" ? this._backup(true) : null,
        this._invite(db, render, a.access),
        this._people(db, invites, members, render, owner, a.id),
        owner ? this._visibility(db, a.settings, render, focus !== "backup") : null,
        this._device(),
      ].filter(Boolean)) // replaceChildren would print null as text
    }
    await render()
    if (dlg.isConnected) dlg.showModal()
  }

  // A backup key is one more device of this visitor, kept by the person.
  _backup(first) {
    const box = h("section")
    const intro = () => box.replaceChildren(
      h("h3", {}, "Backup key"),
      h("p", { className: first ? "" : "muted" }, "This browser is your way in. A backup key gets you back in from another device, or after clearing this browser. Keep it in a password manager."),
      h("div", { className: "row" }, h("button", { className: first ? "main" : "", onclick: make }, "Save a backup key")),
    )
    const make = async () => {
      const server = this.getAttribute("server") || undefined
      const text = await visitor(server ? { server } : {}).backup()
      const file = URL.createObjectURL(new Blob([text], { type: "application/json" }))
      box.replaceChildren(
        h("h3", {}, "Backup key"),
        h("p", {}, "Save this now. It's shown once, and anyone with it can act as you. To use it, restore it on the new device; to cancel it, sign out its device."),
        h("textarea", { className: "key", readOnly: true, rows: 4, value: text, "aria-label": "Backup key" }),
        h("div", { className: "row" },
          h("button", { onclick: e => { navigator.clipboard?.writeText(text); e.target.textContent = "Copied" } }, "Copy"),
          h("a", { href: file, download: "cubby-backup-key.json", className: "button" }, "Download"),
        ),
      )
    }
    intro()
    return box
  }

  // A pairing link to this page: opened on a phone or another computer, it
  // makes that browser this visitor, with every space. The way in for your
  // own new devices, also on a server that lets new people in only by invite.
  _device() {
    const box = h("section")
    const intro = () => box.replaceChildren(
      h("h3", {}, "Your other devices"),
      h("p", { className: "muted" }, "Open this page as you on a phone or another computer, with all your spaces."),
      h("div", { className: "row" }, h("button", { onclick: make }, "Link a device")),
    )
    const make = async () => {
      const server = this.getAttribute("server") || undefined
      const p = await visitor(server ? { server } : {}).pair({ base: this.getAttribute("base") || undefined })
      const qr = h("div", { className: "qr" })
      qr.innerHTML = qrSvg(p.url)
      const status = h("p", { className: "muted" }, `Open it on the other device within 10 minutes. It works once. Code ${p.display}.`)
      box.replaceChildren(
        h("h3", {}, "Your other devices"),
        h("input", { type: "text", readOnly: true, className: "link", value: p.url, "aria-label": "Device link" }),
        h("div", { className: "row" },
          h("button", { onclick: e => { navigator.clipboard?.writeText(p.url); e.target.textContent = "Copied" } }, "Copy"),
          h("button", { onclick: () => p.cancel().catch(() => {}) }, "Cancel"),
        ),
        qr,
        status,
      )
      p.done.then(({ device }) => { status.textContent = `Linked ${device.label || "a device"}.` },
        err => { status.textContent = err.code === "pairing_code_cancelled" ? "Cancelled." : "This link expired. Make a new one." })
    }
    intro()
    return box
  }

  // One way to make an invite: a level next to the button (your level, or
  // the page's access attribute when that's lower), any number of people
  // and 7 days, with those two under More options.
  _invite(db, rerender, mine) {
    const name = h("input", { type: "text", placeholder: "Who is it for? (optional)", "aria-label": "Who is it for?" })
    const result = h("div")
    const top = mine === "owner" ? "all" : mine
    const asked = this.getAttribute("access")
    const start = asked !== "owner" && LEVELS.indexOf(asked) >= 0 && LEVELS.indexOf(asked) < LEVELS.indexOf(top) ? asked : top
    const level = h("select", { "aria-label": "Level" },
      ...Object.entries(LEVEL_NAMES).filter(([v]) => v !== "owner" && LEVELS.indexOf(v) <= LEVELS.indexOf(top))
        .map(([v, t]) => h("option", { value: v, selected: v === start }, t)),
      mine === "owner" ? h("option", { value: "owner" }, "Owner (one person, at most 7 days)") : null)
    const uses = h("input", { type: "number", min: 1, placeholder: "any", style: "width:5em", "aria-label": "People" })
    const days = h("input", { type: "number", min: 1, value: 7, style: "width:5em", "aria-label": "Days" })
    const forever = h("input", { type: "checkbox", "aria-label": "No end" })
    const more = h("details", {},
      h("summary", { className: "muted" }, "More options"),
      h("div", { className: "row" }, "People", uses, "Days", days, h("label", {}, forever, " no end")),
    )
    const hint = h("p", { className: "muted" })
    const describe = () => {
      const n = Number(days.value) || 7
      const span = forever.checked ? "with no end" : `for ${n} day${n === 1 ? "" : "s"}`
      hint.textContent = level.value === "owner" ? "An owner link works once, for at most 7 days, and makes that person an owner."
        : level.value === "read" ? `A view-only link: anyone you send it to can look ${span}, not change anything.`
        : `A link works for anyone you send it to ${span} and gives "${LEVEL_NAMES[level.value]}".`
    }
    level.onchange = days.oninput = forever.onchange = describe
    describe()
    const make = async () => {
      const label = name.value.trim()
      const o = { label, base: this.getAttribute("base") || undefined }
      if (level.value !== top) o.access = level.value
      if (level.value === "owner") o.uses = 1
      else if (uses.value) o.uses = Number(uses.value)
      o.ttl = forever.checked && level.value !== "owner" ? null : `${Number(days.value) || 7}d`
      if (forever.checked && o.ttl === null && !confirm("Anyone with this link can join until you cancel it. Continue?")) return
      const inv = await db.invites.create(o)
      this.dispatchEvent(new CustomEvent("cubby-invite", { detail: inv, bubbles: true, composed: true }))
      const link = h("input", { type: "text", readOnly: true, className: "link", value: inv.link })
      const qr = h("div", { className: "qr" })
      qr.innerHTML = qrSvg(inv.link)
      const who = inv.uses === null ? "anyone with the link" : inv.uses === 1 ? "one person" : `${inv.uses} people`
      result.replaceChildren(
        h("p", {}, label ? `Invite for ${label}: ` : "", `${LEVEL_NAMES[inv.access]}, ${who}, ${inv.expires ? "until " + when(inv.expires) : "no end"}.`),
        link,
        h("div", { className: "row" },
          h("button", { onclick: e => { navigator.clipboard?.writeText(inv.link); e.target.textContent = "Copied" } }, "Copy"),
          navigator.share ? h("button", { onclick: () => navigator.share({ url: inv.link, title: "Invite" }).catch(() => {}) }, "Share") : null,
        ),
        qr,
      )
      this._changed()
    }
    return h("section", {},
      h("h3", {}, "Invite"),
      h("div", { className: "row" }, name),
      h("div", { className: "row" }, level, h("button", { className: "main", onclick: make }, "Create link")),
      hint,
      more,
      result,
    )
  }

  _people(db, invites, members, rerender, owner, me) {
    const pending = invites.filter(t => t.state === "active")
    const act = fn => async () => { await fn(); this._changed(); rerender() }
    const others = members.filter(m => m.id !== me)
    const level = m => m.access === "banned" ? h("span", { className: "muted" }, " · banned") :
      h("select", { "aria-label": "Level", onchange: async e => { await db.members.set(m.id, e.target.value); this._changed(); rerender() } },
        ...Object.entries(LEVEL_NAMES).map(([v, t]) => h("option", { value: v, selected: v === m.access }, t)))
    return h("section", {},
      owner ? h("h3", {}, "People") : null,
      !owner ? null : others.length ? h("ul", {}, others.map(m => h("li", {},
        h("span", {}, m.label || m.id, h("span", { className: "muted" }, ` · joined ${ago(m.since)}, active ${ago(m.lastSeen)}`)),
        h("span", { className: "row" }, level(m),
          h("button", { onclick: act(() => db.members.remove(m.id)) }, m.access === "banned" ? "Lift ban" : "Remove")),
      ))) : h("p", { className: "muted" }, "Nobody has joined yet."),
      pending.length ? h("div", {},
        h("p", { className: "muted" }, "Open invites"),
        h("ul", {}, pending.map(t => h("li", {},
          h("span", {}, t.label || "Invite", h("span", { className: "muted" },
            ` · ${t.uses === null ? "any number" : `${t.uses} left`}, ${t.expires ? "until " + when(t.expires) : "no end"}`)),
          h("span", { className: "row" },
            h("button", { onclick: act(() => db.invites.update(t.id, { ttl: "7d" })) }, "Extend"),
            h("button", { onclick: act(() => t.members ? db.invites.update(t.id, { uses: 0 }) : db.invites.revoke(t.id)) }, "Cancel"),
          ),
        ))),
      ) : null,
    )
  }

  _visibility(db, settings, rerender, backup) {
    const current = settings?.anyone
    return h("section", {},
      h("h3", {}, "Who can see this"),
      ANYONE.map(([value, title, warning]) => h("label", { className: "choice" },
        h("input", {
          type: "radio", name: "anyone", checked: value === current,
          onchange: async e => {
            if (value !== "none" && !confirm(warning + " Continue?")) { e.target.checked = false; rerender(); return }
            await db.settings({ anyone: value })
            this._changed()
            rerender()
          },
        }), " ", title)),
      backup ? this._backup(false) : null,
    )
  }
}

if (typeof customElements !== "undefined" && !customElements.get("cubby-share")) {
  customElements.define("cubby-share", CubbyShare)
}
