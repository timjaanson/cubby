// A server where only creators create spaces: guests write in open spaces
// and join by invite; an enrollment link (#enroll=) makes a creator, a
// pairing link (#pair=) makes a browser that creator. Also db.claim(). S is
// that server, CODE and CODE2 enrollment codes.
const S = process.env.S
// A page address kv.js reads #enroll= and #pair= from.
const page = { hash: "", pathname: "/app/", search: "", get href() { return "https://example.com" + this.pathname + this.search + this.hash } }
globalThis.location = page
globalThis.history = { state: null, replaceState(_s, _t, url) { page.hash = url.includes("#") ? url.slice(url.indexOf("#")) : "" } }
const { kv, visitor, KvError } = await import(process.env.MOD)
const assert = (c, m) => { if (!c) { console.error("FAIL:", m); process.exit(1) } }
const opt = (k, extra = {}) => ({ server: S, keyName: k, ...extra })

// A guest: registers freely, can't start a space.
const guest = visitor(opt("stranger"))
const e1 = await guest.createSpace().catch(e => e)
assert(e1 instanceof KvError && e1.code === "create_not_allowed" && e1.status === 403, "stranger " + e1?.code)
const guestId = await guest.id()

// An enrollment link upgrades the visitor this device already is.
page.hash = "#space=x-y&enroll=" + process.env.CODE
const { space: guestSpace } = await guest.createSpace()
assert(guestSpace && (await guest.id()) === guestId, "guest upgraded in place")
assert(page.hash === "#space=x-y", "enroll taken from the address: " + page.hash)

// A used one: a notice, and the new browser is still a guest.
page.hash = "#enroll=" + process.env.CODE2
const anna = visitor(opt("anna"))
const annaId = await anna.id()
assert(/^u_/.test(annaId) && page.hash === "", "anna id " + annaId)
const { space } = await anna.createSpace({ prefix: "club", anyone: "post" })
page.hash = "#enroll=" + process.env.CODE2
const late = visitor(opt("late"))
await late.id()
const e2 = await late.createSpace().catch(e => e)
assert(e2?.code === "create_not_allowed", "used code leaves a guest " + e2?.code)

// A guest writes in an open space from a bare link.
const voter = kv(space, opt("voter"))
await voter.by("me").set("vote", "tacos")
assert((await voter.by("me").get("vote")).value === "tacos", "guest vote")

// An invite link: a level in that space, not creating.
const club = kv(space, opt("anna"))
await club.shared.set("title", "Club")
const { invite } = await club.invites.create({ access: "all" })
const bob = kv(space, opt("bob"))
const me = await bob.open({ invite })
assert(me.access === "all" && me.invite.status === "redeemed", "bob open " + JSON.stringify(me))
assert((await bob.shared.get("title")).value === "Club", "bob reads")
const e3b = await visitor(opt("bob")).createSpace().catch(e => e)
assert(e3b?.code === "create_not_allowed", "invited bob creates " + e3b?.code)

// A bad invite on a new browser: a notice status, no throw; it's a guest.
const carol = kv(space, opt("carol"))
const m2 = await carol.open({ invite: "inv_" + "a".repeat(43) })
assert(m2.access === "post" && m2.invite.status === "invalid", "carol " + JSON.stringify(m2))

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
