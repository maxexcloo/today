local DataStorage = require("datastorage")
local Store = require("today/store")

local made = 0

local function fresh()
    made = made + 1
    return Store.open(("%s/store-%d"):format(DataStorage:getDataDir(), made))
end

local function pressed(store)
    local all = {}
    for n, each in ipairs(store.pending) do all[n] = each.key .. " " .. each.action end
    return all
end

test("presses wait in order, and later ones replace those they undo", function()
    local store = fresh()
    local one, two = { id = 1, title = "One", url = "https://a.example" }, { title = "Two", source = "hn", url = "https://b.example" }
    store:press(one, "skip", 100)
    store:press(two, "save", 101)
    expect({ one.read, two.saved }, { true, true })
    store:press(one, "unread", 102)
    expect(pressed(store), { "url https://b.example save", "id 1 unread" })
    store:press(one, "read", 103)
    store:press(one, "skip", 104) -- It was still opened.
    store:press(one, "save", 105)
    store:press(two, "unsave", 106)
    expect(pressed(store), { "id 1 read", "id 1 save", "url https://b.example unsave" })
    expect({ one.read, one.saved, two.saved }, { true, true, false })

    -- They are still there after KOReader closes.
    local again = Store.open(store.dir)
    expect(pressed(again), pressed(store))
    again:settle(again.pending[1])
    expect(pressed(Store.open(store.dir)), { "id 1 save", "url https://b.example unsave" })
end)

test("presses have the server's addresses", function()
    local function request(press) return { Store.request(press) } end
    expect(request{ action = "read", id = 12 }, { "/item/12/read", {} })
    expect(request{ action = "unread", id = 12 }, { "/item/12/unread", {} })
    expect(request{ action = "save", id = 12 }, { "/item/12/save", { value = "1" } })
    expect(request{ action = "unsave", source = "hn", url = "https://b.example" }, { "/item/0/save", { source = "hn", url = "https://b.example", value = "0" } })
end)

test("a press made while others are sent stays", function()
    local store = fresh()
    local item = { id = 1, title = "One", url = "https://a.example" }
    store:press(item, "save", 100)
    local sent = store.pending[1]
    store:press(item, "unsave", 101)
    store:settle(sent)
    expect(pressed(store), { "id 1 unsave" })
end)

test("older copies show what was pressed since", function()
    local store = fresh()
    store:press({ id = 1, title = "One", url = "a" }, "skip", 100)
    local function shown(at) return store:overlay({ { id = 1, read = false, saved = true, url = "a" } }, at)[1] end
    expect(shown(200).read, true) -- The server hasn't been sent it yet.
    store:settle(store.pending[1])
    expect(shown(99).read, true)
    expect(shown(99).saved, true)
    expect(shown(200).read, false) -- What it says since then counts.
    store:press({ id = 1, title = "One", url = "a" }, "skip", 300)
    store:settle(store.pending[1], true)
    expect(shown(99).read, false) -- It refused.
end)

test("only so many threads are kept", function()
    local store = fresh()
    local function files()
        local n = 0
        for name in require("libs/libkoreader-lfs").dir(store.dir) do
            if name:match("^thread%-") then n = n + 1 end
        end
        return n
    end
    for n = 1, 4 do store:keepThread("/api/item?id=" .. n, "body " .. n, { id = n, title = "T" .. n }, 100 + n, 3) end
    expect(store:thread("/api/item?id=1"), nil)
    expect({ store:thread("/api/item?id=4") }, { "body 4", 104 })
    expect({ #store.threads, files() }, { 3, 3 })
    store:keepThread("/api/item?id=2", "newer", { id = 2, title = "T2" }, 200, 3)
    expect({ #store.threads, files() }, { 3, 3 })
    expect(store.threads[1].item.id, 2)
    store:prune(1)
    expect({ files(), (store:thread("/api/item?id=2")) }, { 1, "newer" })
    expect((Store.open(store.dir):thread("/api/item?id=2")), "newer")
end)

test("the last copy of a list is kept", function()
    local store = fresh()
    expect(store:list("top"), nil)
    store:keepList("top", "{}", 100)
    store:keepList("top", '{"items":[]}', 200)
    expect({ Store.open(store.dir):list("top") }, { '{"items":[]}', 200 })
end)
