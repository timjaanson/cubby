// cubby page UI: small pieces kv.js shows on a page, kept out of kv.js so
// the data client stays free of DOM code and runs anywhere. kv.js loads this
// file itself, next to it, only when there is something to show.
//
//   import { notice } from "https://kv.example.com/ui.js"
//   notice({ title: "Saved", text: "Your vote is in." })
//
// notice() shows one small message at the bottom of the page, in the top
// layer, in its own shadow DOM: page styles don't reach it and it doesn't move
// anything. A second call replaces the first. Style it with ::part(notice) or
// --cubby-notice-bg, --cubby-notice-fg, --cubby-notice-radius on
// cubby-notice. It is light or dark as the page's color-scheme says. Hide
// it for good with cubby-notice { display: none }.

const CSS = `
:host {
  position: fixed; inset: auto 0 1rem 0; z-index: 2147483000;
  margin: 0 auto; padding: 0; border: 0; background: none; overflow: visible;
  width: fit-content; max-width: min(26rem, calc(100vw - 2rem));
  color: inherit; font: inherit;
}
.box {
  display: flex; gap: .75em; align-items: flex-start;
  padding: .7em .7em .7em 1em; box-sizing: border-box;
  background: var(--cubby-notice-bg, Canvas); color: var(--cubby-notice-fg, CanvasText);
  border: 1px solid #8885; border-radius: var(--cubby-notice-radius, 10px);
  box-shadow: 0 6px 24px #0003; font-size: .95em; line-height: 1.35;
  animation: in .16s ease-out;
}
.msg { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.title { display: block; font-weight: 600; }
.text { display: block; opacity: .8; margin-top: .1em; }
.text:empty { display: none; }
button {
  font: inherit; font-size: 1.2em; line-height: 1; color: inherit; background: none;
  border: 0; border-radius: 6px; padding: .1em .35em; cursor: pointer; opacity: .6;
}
button:hover, button:focus-visible { opacity: 1; background: #8882; }
@keyframes in { from { opacity: 0; transform: translateY(.5em); } }
@media (prefers-reduced-motion: reduce) { .box { animation: none; } }
`

const Base = typeof HTMLElement === "undefined" ? class {} : HTMLElement

class CubbyNotice extends Base {
  constructor() {
    super()
    const root = this.attachShadow({ mode: "open" })
    root.innerHTML = `<style>${CSS}</style><div class="box" part="notice" role="status" aria-live="polite">` +
      `<div class="msg"><span class="title"></span><span class="text"></span></div>` +
      `<button type="button" aria-label="Close">×</button></div>`
    this._timer = 0
    this._left = 0
    root.querySelector("button").onclick = () => this.close()
    this.addEventListener("keydown", e => { if (e.key === "Escape") this.close() })
    // Hover or focus pauses the fade, leaving restarts it.
    const pause = () => { clearTimeout(this._timer); this._timer = 0 }
    const resume = () => { if (this._left && !this.matches(":hover, :focus-within")) this._arm(this._left) }
    this.addEventListener("pointerenter", pause)
    this.addEventListener("focusin", pause)
    this.addEventListener("pointerleave", resume)
    this.addEventListener("focusout", resume)
  }

  show({ title = "", text = "", persist = false, timeout = 8000 } = {}) {
    const r = this.shadowRoot
    r.querySelector(".title").textContent = title
    r.querySelector(".text").textContent = text
    if (!this.isConnected) document.body.append(this)
    if (typeof this.showPopover === "function") {
      if (!this.hasAttribute("popover")) this.setAttribute("popover", "manual")
      if (!this.matches(":popover-open")) this.showPopover()
    }
    clearTimeout(this._timer)
    this._left = persist ? 0 : timeout
    if (this._left) this._arm(this._left)
  }

  _arm(ms) {
    clearTimeout(this._timer)
    this._timer = setTimeout(() => this.close(), ms)
  }

  close() {
    clearTimeout(this._timer)
    this._left = 0
    this.remove()
  }
}

if (typeof customElements !== "undefined" && !customElements.get("cubby-notice")) {
  customElements.define("cubby-notice", CubbyNotice)
}

// Shows a notice: { title, text, persist, timeout }. It fades after timeout
// ms (8 s; paused while hovered or focused) unless persist is true. Returns
// { close }. Does nothing outside a page.
export function notice(o = {}) {
  if (typeof document === "undefined" || !document.body) return { close() {} }
  const el = document.querySelector("cubby-notice") || document.createElement("cubby-notice")
  el.show(o)
  return { close: () => el.close() }
}

const INVITE = {
  expired: ["This invite link has expired", "Ask whoever sent it for a new one."],
  used_up: ["This invite link has already been used", "Ask whoever sent it for a new one."],
  revoked: ["This invite link no longer works", "Ask the space's owner for a new one."],
  unknown: ["This invite link doesn't work", "Check that you opened the whole link, or ask for a new one."],
}

// The notice kv.js shows after db.open() redeemed an invite. n is what the
// page's notice hook got; text is its { title, text } if it returned one.
export function inviteNotice(n, text) {
  let [title, body] = n.status === "redeemed" ? ["", ""]
    : n.status === "banned"
      ? ["You can't join this space", n.expires ? `An owner blocked you until ${new Date(n.expires).toLocaleString()}.` : "An owner of this space blocked you."]
      : INVITE[n.reason] || INVITE.unknown
  if (text) ({ title = title, text: body = body } = text)
  return notice({ title, text: body, persist: n.access === "none" })
}

const ENROLL = {
  create_not_allowed: ["You can't start a space here yet", "This server lets people start spaces after an invite. Open an invite link someone sent you, or a device link from a device where you already use it."],
  enroll_code_invalid: ["This sign-up link doesn't work", "It was already used or has expired. Ask for a new one."],
  enroll_failed: ["This sign-up link didn't go through", "Reload the page to try again."],
}

// The notice kv.js shows when starting a space was refused, or an
// enrollment link failed: code is create_not_allowed, enroll_code_invalid
// or enroll_failed.
export function enrollNotice(code) {
  const [title, text] = ENROLL[code] || ENROLL.create_not_allowed
  return notice({ title, text, persist: true })
}
