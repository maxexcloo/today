-- Goes through the plugin as a reader does, with KOReader's own widgets and a made-up server.
local Api = require("today/api")
local DataStorage = require("datastorage")
local NetworkMgr = require("ui/network/manager")
local Screen = require("device").screen
local Trapper = require("ui/trapper")
local UIManager = require("ui/uimanager")
local rapidjson = require("rapidjson")

local Today = dofile(os.getenv("TODAY_PLUGIN") .. "/main.lua")
local settings_path = DataStorage:getSettingsDir() .. "/today.lua"
local shots = os.getenv("TODAY_SHOTS") -- A folder to keep pictures of the screens in, to look at.
local subprocess = Trapper.dismissableRunInSubprocess

local wifi, server -- Whether there is Wi-Fi, and what it answers by address.
local asked -- The requests it had.

NetworkMgr.isConnected = function() return wifi end
Api.request = function(request)
    local path = request.url:match("^https://today%.example(/.*)$")
    local body = request.source and request.source() or nil
    asked[#asked + 1] = request.method .. " " .. path .. (body and body ~= "" and " " .. body or "")
    local found = server[path] or server[request.method]
    if type(found) == "string" then return nil, found end
    if type(found) == "number" then return 1, found, {} end
    if not found then return 1, 404, { ["content-type"] = "text/plain" } end
    request.sink(rapidjson.encode(found))
    return 1, 200, { ["content-type"] = "application/json; charset=utf-8" }
end

local function write(path, text)
    local file = assert(io.open(path, "w"))
    file:write(text)
    file:close()
end

local function story(id, title, more)
    local item = { id = id, title = title, url = "https://example.com/" .. id, discussion_url = "https://news.ycombinator.com/item?id=" .. id, source = "hn",
        place = "example.com", points = 10 * id, comments = id, heading = "Today", read = false, saved = false, unlikely = false, thread = "/api/item?id=" .. id, at = "2026-03-01T10:00:00Z" }
    for key, value in pairs(more or {}) do item[key] = value end
    return item
end

local function thread(item)
    return { item = item, body = "<p>The post of " .. item.title .. "</p>", summary = "Most agree.", link = "", replies = {
        { author = "reader", body = '<p>A comment with <a href="https://example.com/linked">a link</a> and <code>code</code>.</p><blockquote>Quoted</blockquote>', at = "2026-03-01T11:00:00Z", replies = {
            { author = "poster", poster = true, points = 4, body = "<p>An answer that goes on for long enough to take more than one line on the screen of a reader, as most do.</p>", replies = {} },
        } },
    } }
end

-- Starts again with nothing kept, and closes all there is.
local function start(settings)
    os.execute("rm -rf '" .. DataStorage:getDataDir() .. "/today' '" .. settings_path .. "' '" .. settings_path .. ".old'")
    while #UIManager._window_stack > 0 do UIManager:close(UIManager._window_stack[#UIManager._window_stack].widget) end
    if settings ~= false then
        write(settings_path, settings or 'return { ["address"] = "https://today.example", ["access_client_id"] = "id.access", ["access_client_secret"] = "hidden-secret" }')
    end
    Trapper.dismissableRunInSubprocess = function(_, task) return true, task() end
    wifi, asked = true, {}
    local one, two, three = story(1, "A first story"), story(2, "A second story, whose title is long enough that it goes on to another line in a list", { read = true }), story(3, "A third story", { heading = "Yesterday", unlikely = true })
    server = {
        POST = {},
        ["/api/briefing"] = {
            briefing = { at = "2026-03-01T06:00:00Z", points = { { id = 1, title = "A first story", text = "Someone wrote a first story, which the briefing says more of.", source = "hn", url = "https://example.com/1", discussion_url = "https://news.ycombinator.com/item?id=1" } } },
            day = { weather = "Sunny, 25°", events = { "9:00 am Dentist" } },
            counts = { saved = 4, unread = { total = 7, by_source = { hn = 5, reddit = 2 } } },
        },
        ["/api/stories?source=top"] = { items = { one, three }, choices = {}, more = "" },
        ["/api/stories?source=hn"] = { items = { one, two, three }, more = "/api/stories?day=2026-02-27&source=hn", choices = {
            { name = "sort", label = "Sort", options = { { label = "Newest", value = "", current = true }, { label = "Most Points", value = "top", current = false } } },
        } },
        ["/api/stories?source=hn&sort=top"] = { items = { two }, more = "", choices = {} },
        ["/api/stories?day=2026-02-27&source=hn"] = { items = { story(4, "An older story", { heading = "Friday, 27 February" }) }, more = "", choices = {} },
        ["/api/stories?source=reddit"] = { items = {}, more = "", choices = {} },
        ["/api/stories?source=saved"] = { items = { story(5, "Saved", { saved = true, heading = "", thread = "" }) }, more = "", choices = {} },
        ["/api/stories?source=reddit&sub=one"] = { items = {}, more = "", choices = {} },
        ["/api/subreddits"] = { subreddits = { { name = "one", unread = 2 } } },
        ["/api/item?id=1"] = thread(one),
        ["/api/item?id=3"] = thread(three),
    }
    local entries = {}
    local plugin = Today:new{ ui = { menu = { registerToMainMenu = function(_, each) each:addToMainMenu(entries) end } } }
    expect(entries.today.text, "Today")
    return plugin, entries.today.callback
end

local function top() return UIManager._window_stack[#UIManager._window_stack].widget end

-- What is shown, drawn as it would be.
local function picture(name)
    UIManager:forceRePaint()
    if shots then Screen:shot(shots .. "/" .. name .. ".png") end
end

local function row(text, menu)
    for _, each in ipairs((menu or top()).item_table) do
        if each.text:find(text, 1, true) then return each end
    end
    error(text .. " isn't in the list")
end

local function texts(menu)
    local all = {}
    for n, each in ipairs((menu or top()).item_table) do all[n] = each.text end
    return all
end

local function tap(text)
    local menu = top()
    menu:onMenuSelect(row(text, menu))
end

-- Presses a button of the dialog on top.
local function button(text)
    for _, line in ipairs(top().buttons) do
        for _, each in ipairs(line) do
            if each.text:find(text, 1, true) then return each.callback() end
        end
    end
    error("there is no " .. text)
end

local function dismiss(text)
    has(top().text, text)
    UIManager:close(top())
end

test("home, a list, its next page and its choices", function()
    local _, open = start()
    open()
    picture("home")
    expect(texts(), { "Top", "Hacker News", "Reddit", "Subreddits", "Saved", "Downloaded", "Your Day", "Sunny, 25°", "9:00 am Dentist", "Daily Briefing", "Someone wrote a first story, which the briefing says more of." })
    expect(row("Hacker News").mandatory, "5")
    tap("Hacker News")
    picture("list")
    expect(top().item_table[1].text, "Today")
    expect({ row("A first story").dim, row("A second").dim, row("A second").mandatory }, { false, true, "✓" })
    row("Yesterday · Probably Not for You")
    local menu = top()
    tap("More…")
    expect(top(), menu)
    expect(texts()[#texts()], "An older story · example.com · 40 Points · 4 Comments")
    row("Friday, 27 February")

    menu:onLeftButtonTap()
    picture("choices")
    button("Sort: Newest")
    button("Most Points")
    expect(top(), menu)
    expect(asked[#asked], "GET /api/stories?source=hn&sort=top")
    expect(#texts(), 2)
end)

test("a thread is read, then pressed on", function()
    local plugin, open = start()
    open()
    tap("Hacker News")
    local menu = top()
    tap("A first story")
    picture("thread")
    local viewer = top()
    expect(viewer.title, "example.com")
    has(viewer.html, "Most agree.")
    expect({ asked[#asked - 1], asked[#asked] }, { "GET /api/item?id=1", "POST /item/1/read" })
    expect(row("A first story", menu).mandatory, "✓")
    viewer.on_menu(viewer)
    picture("actions")
    button("Mark as Unread")
    expect(asked[#asked], "POST /item/1/unread")
    expect(row("A first story", menu).mandatory, "")
    viewer.on_menu(viewer)
    button("Save")
    expect(asked[#asked], "POST /item/1/save value=1")
    viewer.on_menu(viewer)
    button("Show Link as QR Code")
    picture("code")
    UIManager:close(top())
    viewer.on_link("https://example.com/linked")
    UIManager:close(top())
    viewer.on_link("javascript:alert(1)")
    expect(top(), viewer)
    viewer:onClose()
    expect(top(), menu)
    row("A third story").hold_callback()
    button("Mark as Read")
    expect(asked[#asked], "POST /item/3/skip")
    expect(#plugin.store.pending, 0)
end)

test("threads are downloaded and read without Wi-Fi", function()
    local plugin, open = start()
    open()
    top():onLeftButtonTap()
    button("Download Threads")
    dismiss("2 of 2 threads are ready")
    wifi, asked = false, {}
    while #UIManager._window_stack > 0 do UIManager:close(top()) end
    open()
    picture("offline")
    has(top().subtitle, "No Wi-Fi · Just Now")
    tap("Downloaded")
    expect(texts(), { "A first story · example.com · 10 Points · 1 Comment", "A third story · example.com · 30 Points · 3 Comments" })
    tap("A third story")
    has(top().html, "The post of A third story")
    has(top().note, "No Wi-Fi")
    top():onClose()
    row("A first story").hold_callback()
    button("Save")
    expect(asked, {})
    expect(#plugin.store.pending, 2)

    -- They are sent, in order, once there is Wi-Fi. What can't be sent stays.
    wifi, server.POST = true, 503
    plugin:onNetworkConnected()
    expect(asked, { "POST /item/3/read" })
    expect(#plugin.store.pending, 2)
    server.POST, asked = {}, {}
    plugin:onNetworkConnected()
    expect(asked, { "POST /item/3/read", "POST /item/1/save value=1" })
    expect(#plugin.store.pending, 0)
end)

test("a press the server won't take is dropped and said", function()
    local plugin, open = start()
    open()
    server.POST = 409
    plugin:press(story(1, "A first story", { saved = true }), "unsave")
    dismiss("A Karakeep list holds this")
    expect(#plugin.store.pending, 0)
end)

test("a press made while others are sent goes next", function()
    local plugin, open = start()
    open()
    local usual = Trapper.dismissableRunInSubprocess
    Trapper.dismissableRunInSubprocess = function(_, task)
        Trapper.dismissableRunInSubprocess = usual
        plugin:press(story(3, "A third story"), "save")
        return true, task()
    end
    asked = {}
    plugin:press(story(1, "A first story"), "skip")
    expect(asked, { "POST /item/1/skip", "POST /item/3/save value=1" })
    expect(#plugin.store.pending, 0)
end)

test("without Wi-Fi or a copy, it offers Wi-Fi", function()
    local plugin, open = start()
    open()
    wifi = false
    tap("Saved")
    picture("wifi")
    has(top().text, "There is no Wi-Fi")
    local usual = NetworkMgr.turnOnWifiAndWaitForConnection
    UIManager:close(top())
    NetworkMgr.turnOnWifiAndWaitForConnection = function(_, callback)
        wifi = true
        callback()
    end
    plugin:connected(function() plugin:showList("Saved", "/api/stories?source=saved", "saved") end)
    local next_tick = UIManager.nextTick
    UIManager.nextTick = function(_, task) task() end
    top().ok_callback()
    UIManager.nextTick, NetworkMgr.turnOnWifiAndWaitForConnection = next_tick, usual
    row("Saved", UIManager._window_stack[#UIManager._window_stack - 1].widget)
end)

test("failures are said, and the last copy stands in", function()
    local _, open = start()
    open()
    tap("Hacker News")
    server["/api/stories?source=hn"] = 502
    top():onLeftButtonTap()
    button("Refresh")
    picture("failure")
    dismiss("The server failed (502)")
    row("A first story")
    server["/api/item?id=3"] = 302
    tap("A third story")
    dismiss("sends this on to another address")
    server["/api/stories?source=top"] = "Temporary failure in name resolution"
    while #UIManager._window_stack > 1 do UIManager:close(top()) end
    tap("Top")
    dismiss("can't be found")
end)

test("the settings file", function()
    local plugin, open = start(false)
    open()
    picture("settings")
    expect(top().title, "Today Server")
    expect(#top():getFields(), 3)
    top():onCloseKeyboard()

    plugin, open = start('return { ["access_client_secret"] = "hidden-secret, }')
    open()
    has(top().text, "can't be read")
    hasnt(top().text, "hidden")
    expect(plugin.settings, nil)

    plugin, open = start('return { ["address"] = "http://today.example", ["access_client_id"] = "id", ["access_client_secret"] = "hidden-secret" }')
    open()
    expect(asked, {})
    dismiss("must start with https://")
    local dialog = top()
    for _, field in ipairs(dialog:getFields()) do hasnt(field, "hidden") end
    for _, field in ipairs(dialog.fields) do hasnt(field.text .. field.hint, "hidden") end
    dialog.input_fields[1]:setText("https://today.example/")
    dialog.button_table:getButtonById("close")
    button("Save")
    expect(plugin.settings:readSetting("address"), "https://today.example")
    expect(plugin.settings:readSetting("access_client_secret"), "hidden-secret") -- It was left empty, so it stays.
    row("Hacker News")
end)

test("nothing logged or kept has the secret", function()
    local logger = require("logger")
    local said, usual = {}, {}
    for _, level in ipairs{ "dbg", "info", "warn", "err" } do
        usual[level] = logger[level]
        logger[level] = function(...) said[#said + 1] = require("dump")({ ... }) end
    end
    local _, open = start()
    open()
    tap("Hacker News")
    tap("A first story")
    for _, each in ipairs{ 302, 403, 500, "certificate verify failed" } do
        server["/api/item?id=3"] = each
        top():onClose()
        tap("A third story")
        hasnt(top().text, "hidden")
        UIManager:close(top())
        top():onMenuSelect(row("A first story"))
    end
    for level, each in pairs(usual) do logger[level] = each end
    hasnt(table.concat(said, "\n"), "hidden")
    local kept = io.popen("cat '" .. DataStorage:getDataDir() .. "'/today/*")
    hasnt(kept:read("*a"), "hidden")
    kept:close()
end)

test("a deep thread stays wide enough to read", function()
    local _, open = start()
    local said = "<p>It depends on what you mean by it, as the people who made the first one have said more than once.</p>"
    local replies = {}
    for n = 9, 1, -1 do replies = { { author = "user" .. n, body = said, points = n, at = "2026-03-01T11:00:00Z", replies = replies } } end
    server["/api/item?id=1"].replies = replies
    open()
    tap("Top")
    tap("A first story")
    picture("deep")
    has(top().html, "to user8")
end)

test("answers cross from a subprocess", function()
    local plugin = start()
    plugin:load()
    Trapper.dismissableRunInSubprocess = subprocess
    local value, body
    Trapper:wrap(function() value, body = plugin:get("/api/item?id=1", "Loading…") end)
    for _ = 1, 200 do
        if value or body then break end
        UIManager:shiftScheduledTasksBy(-1e9)
        UIManager:setInputTimeout(0)
        UIManager:handleInput()
        require("ffi/util").usleep(20000)
    end
    expect(value.item.title, "A first story")
    expect(Api.decode(body).summary, "Most agree.")
end)
