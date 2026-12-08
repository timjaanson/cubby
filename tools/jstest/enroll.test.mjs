// An invite-only server: a new browser gets in through an invite, an
// enrollment link (#enroll=) or a pairing link (#pair=), and nothing else.
// Also db.claim(). S is the invite-only server, CODE an enrollment code.
const S = process.env.S
// A page address kv.js reads #enroll= and #pair= from.
const page = { hash: "", pathname: "/app/", search: "", get href() { return "https://example.com" + this.pathname + this.search + this.hash } }
globalThis.location = page
globalThis.history = { state: null, replaceState(_s, _t, url) { page.hash = url.includes("#") ? url.slice(url.indexOf("#")) : "" } }
const { kv, visitor, KvError } = await import(process.env.MOD)
const assert = (c, m) => { if (!c) { console.error("FAIL:", m); process.exit(1) } }
const opt = (k, extra = {}) => ({ server: S, keyName: k, ...extra })

// No way in: a clear error.
const e1 = await visitor(opt("stranger")).createSpace().catch(e => e)
assert(e1 instanceof KvError && e1.code === "enroll_required" && e1.status === 403, "stranger " + e1?.code)

// An enrollment link.
page.hash = "#space=x-y&enroll=" + process.env.CODE
const anna = visitor(opt("anna"))
const annaId = await anna.id()
assert(/^u_/.test(annaId), "anna id " + annaId)
assert(page.hash === "#space=x-y", "enroll taken from the address: " + page.hash)
const { space } = await anna.createSpace({ prefix: "club" })

// A used one fails with its own error.
page.hash = "#enroll=" + process.env.CODE
const e2 = await visitor(opt("late")).id().catch(e => e)
assert(e2?.code === "enroll_code_invalid", "used code " + e2?.code)

// An invite link: the new browser registers through it and joins.
const club = kv(space, opt("anna"))
await club.shared.set("title", "Club")
const { invite } = await club.invites.create({ access: "all" })
const bob = kv(space, opt("bob"))
const me = await bob.open({ invite })
assert(me.access === "all" && me.invite.status === "redeemed", "bob open " + JSON.stringify(me))
assert((await bob.shared.get("title")).value === "Club", "bob reads")
const bobsOwn = await visitor(opt("bob")).createSpace()
assert(bobsOwn.space, "bob creates a space")

// A bad invite on a new browser: a notice status, no throw, no visitor.
const carol = kv(space, opt("carol"))
const m2 = await carol.open({ invite: "inv_" + "a".repeat(43) })
assert(m2.access === "none" && m2.invite.status === "invalid" && m2.id === null, "carol " + JSON.stringify(m2))

// A pairing link opened on a new browser makes it that visitor.
const link = await anna.pair()
page.hash = "#space=" + space + "&pair=" + link.code
const tablet = kv(space, opt("tablet"))
await tablet.shared.set("from", "tablet")
assert((await tablet.shared.get("from")).by === annaId, "tablet is anna")
assert(page.hash === "#space=" + space, "pair taken from the address: " + page.hash)
assert((await link.done).device, "pairing done")

// open() on a page opened from a pairing link signs in first, so the
// level it reports is already the owner's.
const link2 = await anna.pair()
page.hash = "#space=" + space + "&pair=" + link2.code
const phoneMe = await kv(space, opt("phone")).open()
assert(phoneMe.access === "owner" && phoneMe.id === annaId, "open from a pair link " + JSON.stringify(phoneMe))

// claim: first one wins, the late one learns who and how it ended.
const bobClub = kv(space, opt("bob"))
const c1 = await club.claim("job.1", { ttl: "15s" })
assert(c1.won && !c1.signal.aborted, "anna wins")
const c2 = await bobClub.claim("job.1")
assert(!c2.won && c2.state === "working" && c2.by === annaId, "bob loses " + JSON.stringify(c2))
await c1.done({ n: 1 })
const c3 = await bobClub.claim("job.1")
assert(!c3.won && c3.state === "done" && c3.result.n === 1, "done " + JSON.stringify(c3))
const e3 = await c1.done().catch(e => e)
assert(e3 === undefined, "done twice is quiet")

// release lets the next one in.
const c4 = await bobClub.claim("job.2", { ttl: 15 })
await c4.release()
const c5 = await club.claim("job.2", { ttl: 15 })
assert(c5.won, "after release")

// Someone deletes it: the holder's signal aborts at the next renewal.
await bobClub.shared.delete("job.2")
await new Promise(r => setTimeout(r, 5600))
assert(c5.signal.aborted && c5.signal.reason.code === "claim_lost", "lost " + c5.signal.reason)
const e4 = await c5.done().catch(e => e)
assert(e4?.code === "claim_lost", "done after lost " + e4?.code)
const e5 = await club.claim("job.3", { ttl: 5 }).catch(e => e)
assert(e5?.code === "invalid_option", "short ttl")

console.log("enroll ok")
process.exit(0)
