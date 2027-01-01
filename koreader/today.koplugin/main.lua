--[[
Today for KOReader: the menus, settings and network of it. What talks to the server, keeps copies and lays out threads is
in today/.
]]
local ButtonDialog = require("ui/widget/buttondialog")
local ConfirmBox = require("ui/widget/confirmbox")
local DataStorage = require("datastorage")
local Device = require("device")
local Dispatcher = require("dispatcher")
local InfoMessage = require("ui/widget/infomessage")
local LuaSettings = require("luasettings")
local Menu = require("ui/widget/menu")
local MultiInputDialog = require("ui/widget/multiinputdialog")
local NetworkMgr = require("ui/network/manager")
local QRMessage = require("ui/widget/qrmessage")
local SpinWidget = require("ui/widget/spinwidget")
local Trapper = require("ui/trapper")
local UIManager = require("ui/uimanager")
local WidgetContainer = require("ui/widget/container/widgetcontainer")
local lfs = require("libs/libkoreader-lfs")

local Api = require("today/api")
local Store = require("today/store")
local Viewer = require("today/viewer")
local render = require("today/render")

local defaults = { font_size = 20, threads_to_keep = 20 }

-- The lists that the last copy of is kept, with the name and address of each.
local kept_lists = {
    { name = "top", title = "Top", path = "/api/stories?source=top" },
    { name = "hn", title = "Hacker News", path = "/api/stories?source=hn" },
    { name = "reddit", title = "Reddit", path = "/api/stories?source=reddit" },
    { name = "saved", title = "Saved", path = "/api/stories?source=saved" },
}

local Today = WidgetContainer:extend{
    name = "today",
    is_doc_only = false,
}

function Today:init()
    Dispatcher:registerAction("today_open", { category = "none", event = "TodayOpen", title = "Today", general = true })
    self.ui.menu:registerToMainMenu(self)
end

function Today:addToMainMenu(menu_items)
    menu_items.today = {
        text = "Today",
        sorting_hint = "search",
        callback = function() self:onTodayOpen() end,
    }
end

-- Says something that stays until it is tapped.
local function say(text)
    UIManager:show(InfoMessage:new{ text = text })
end

-- Runs a flow that can wait for the network without holding up the screen.
local function run(flow)
    Trapper:wrap(flow)
end

-- Settings

function Today:settingsPath() return DataStorage:getSettingsDir() .. "/today.lua" end

-- Reads the settings file, which may have been changed over USB. What is wrong with it is never quoted, as that could show
-- the secret.
function Today:load()
    local path = self:settingsPath()
    if lfs.attributes(path, "mode") == "file" then
        local ok, found = pcall(dofile, path)
        if not ok or type(found) ~= "table" then
            return nil, "The settings file, " .. path .. ", can't be read. Check its quotes and commas, or delete it."
        end
    end
    self.settings = LuaSettings:open(path)
    self.store = self.store or Store.open(DataStorage:getDataDir() .. "/today")
    local err
    self.api, err = Api.new(self.settings.data)
    return self.api ~= nil, err
end

function Today:number(name)
    return tonumber(self.settings:readSetting(name)) or defaults[name]
end

function Today:askNumber(name, title, min, max, step, done)
    UIManager:show(SpinWidget:new{
        title_text = title,
        value = self:number(name),
        value_min = min,
        value_max = max,
        value_step = step,
        default_value = defaults[name],
        callback = function(spin)
            self.settings:saveSetting(name, spin.value)
            self.settings:flush()
            if done then done() end
        end,
    })
end

function Today:askServer(done)
    local dialog
    local held = (self.settings:readSetting("access_client_secret") or "") ~= ""
    dialog = MultiInputDialog:new{
        title = "Today Server",
        fields = {
            { description = "Address", text = self.settings:readSetting("address") or "https://", hint = "https://today.example" },
            { description = "Cloudflare Access client ID (optional)", text = self.settings:readSetting("access_client_id") or "", hint = "None" },
            { description = "Cloudflare Access client secret", text = "", text_type = "password", hint = held and "Leave empty to keep the one set" or "None" },
        },
        buttons = { {
            { text = "Cancel", id = "close", callback = function() UIManager:close(dialog) end },
            {
                text = "Save",
                is_enter_default = true,
                callback = function()
                    local fields = dialog:getFields()
                    local changed = { address = fields[1], access_client_id = fields[2], access_client_secret = fields[3] }
                    if fields[2]:match("^%s*$") then
                        changed.access_client_secret = "" -- It is no use alone.
                    elseif fields[3] == "" then
                        changed.access_client_secret = self.settings:readSetting("access_client_secret")
                    end
                    local checked, err = Api.check(changed)
                    if not checked then return say(err) end
                    self.settings:saveSetting("address", checked.address)
                    self.settings:saveSetting("access_client_id", checked.id ~= "" and checked.id or nil)
                    self.settings:saveSetting("access_client_secret", checked.secret ~= "" and checked.secret or nil)
                    self.settings:flush()
                    self.api = Api.new(self.settings.data)
                    UIManager:close(dialog)
                    if done then done() end
                end,
            },
        } },
    }
    UIManager:show(dialog)
    dialog:onShowKeyboard()
end

-- Network

-- Runs a flow once there is Wi-Fi, asking before turning it on.
function Today:connected(flow)
    if NetworkMgr:isConnected() then return run(flow) end
    UIManager:show(ConfirmBox:new{
        text = "There is no Wi-Fi. Turn it on?",
        ok_text = "Turn On",
        ok_callback = function()
            UIManager:nextTick(function()
                NetworkMgr:turnOnWifiAndWaitForConnection(function() run(flow) end)
            end)
        end,
    })
end

-- Asks for an address, and gives the answer and its text, or nil and an error. A tap stops it, which has no message.
function Today:get(path, waiting)
    local completed, answer = Trapper:dismissableRunInSubprocess(function() return self.api:send("GET", path) end, waiting)
    if not completed then return nil, { kind = "stopped" } end
    local value, err = self.api:read(answer)
    return value, err or answer.body
end

-- Sends the presses still to be sent, in order, until one can't be. It says so only when asked to.
function Today:send(aloud)
    local pending = self.store.pending
    if #pending == 0 or self.sending then return end
    self.sending = true
    local presses = {}
    for n, press in ipairs(pending) do presses[n] = press end
    local completed, answers = Trapper:dismissableRunInSubprocess(function()
        local answers = {}
        for n, press in ipairs(presses) do
            local path, form = Store.request(press)
            answers[n] = self.api:send("POST", path, form)
            local _, err = self.api:read(answers[n])
            if err and err.kind ~= "refused" then break end
        end
        return answers
    end, aloud and "Sending…" or nil)
    self.sending = false
    if not completed or not answers then return end
    local kept = false
    for n, answer in ipairs(answers) do
        local press = presses[n]
        local _, err = self.api:read(answer)
        if not err then
            self.store:settle(press)
        elseif err.kind == "refused" then
            self.store:settle(press, true)
            say(render.clip(press.title or press.url, 80) .. "\n\n" .. err.message)
        else
            kept = true
            if aloud then say(err.message .. "\n\nYour presses are kept, to be sent later.") end
        end
    end
    if not kept then self:send() end -- Any pressed while those were sent.
end

-- Sends what was pressed without Wi-Fi as soon as there is any.
function Today:onNetworkConnected()
    if lfs.attributes(DataStorage:getDataDir() .. "/today/state.lua", "mode") ~= "file" or not self:load() then return end
    if #self.store.pending > 0 then run(function() self:send() end) end
end

-- Notes a press and sends it if it can be.
function Today:press(item, action)
    self.store:press(item, action, os.time())
    if NetworkMgr:isConnected() then run(function() self:send() end) end
end

-- Lists

-- How old a copy is, and why it is shown.
function Today.age(at, err)
    return (err and "Last Copy · " or "No Wi-Fi · ") .. render.ago(at, os.time())
end

-- A list by its address. One with a name is kept, and its last copy stands in without Wi-Fi or when the server fails.
function Today:list(path, name, waiting)
    local err
    if NetworkMgr:isConnected() then
        local value, body = self:get(path, waiting)
        if value then
            local now = os.time()
            if name then self.store:keepList(name, body, now) end
            return value, now
        end
        err = body
        if err.kind == "stopped" then return nil, err end
    end
    local body, at = nil, nil
    if name then body, at = self.store:list(name) end
    local value = body and Api.decode(body)
    if not value then return nil, err or { kind = "offline" } end
    if err then say(err.message .. "\n\nShowing the last copy.") end
    return value, at, Today.age(at, err)
end

-- Says why a list or thread can't be shown, and offers Wi-Fi when that is all it needs.
function Today:explain(err, again)
    if err.kind == "offline" and not err.message then
        self:connected(again)
    elseif err.message then
        say(err.message)
    end
end

local function newMenu(options)
    options.covers_fullscreen = true
    options.is_borderless = true
    options.is_popout = false
    options.items_max_lines = 4
    options.subtitle = options.subtitle or ""
    options.title_bar_left_icon = "appbar.menu"
    options.onMenuHold = function(_, item)
        if item.hold_callback then item.hold_callback() end
        return true
    end
    local menu = Menu:new(options)
    UIManager:show(menu)
    return menu
end

-- Shows a dialog of buttons, one to a row, each of which closes it.
local function choose(title, buttons)
    local dialog
    local rows = {}
    for _, each in ipairs(buttons) do
        rows[#rows + 1] = { {
            text = each[1],
            callback = function()
                UIManager:close(dialog)
                each[2]()
            end,
        } }
    end
    dialog = ButtonDialog:new{ title = title, title_align = "center", buttons = rows }
    UIManager:show(dialog)
end

local function showCode(text)
    local size = math.floor(math.min(Device.screen:getWidth(), Device.screen:getHeight()) * 0.8)
    UIManager:show(QRMessage:new{ text = text, width = size, height = size })
end

-- What can be done with an item, and then how to show it has been.
function Today:actions(item, shown, more)
    local buttons = {
        { item.read and "Mark as Unread" or "Mark as Read", function()
            self:press(item, item.read and "unread" or "skip")
            shown()
        end },
        { item.saved and "Remove From Saved" or "Save", function()
            self:press(item, item.saved and "unsave" or "save")
            shown()
        end },
        { "Show Link as QR Code", function() showCode(item.url) end },
    }
    if (item.discussion_url or "") ~= "" and item.discussion_url ~= item.url then
        buttons[#buttons + 1] = { "Show Comments as QR Code", function() showCode(item.discussion_url) end }
    end
    for _, each in ipairs(more or {}) do buttons[#buttons + 1] = each end
    choose(render.clip(item.title, 120), buttons)
end

-- The row of an item in a list, which changes with it.
function Today:row(item, update)
    local row = {}
    function row.show()
        row.text, row.mandatory, row.dim = render.line(item), render.marks(item), item.read
    end
    row.show()
    local function changed()
        row.show()
        update()
    end
    row.hold_callback = function() self:actions(item, changed) end
    row.callback = function()
        if (item.thread or "") == "" then return self:actions(item, changed) end
        self:openThread(item, changed)
    end
    return row
end

local function heading(text)
    return { text = text, bold = true, select_enabled = false }
end

-- The rows of some items, under a heading for each day. A group is the last heading there was.
function Today:rows(items, update, group)
    local rows = {}
    for _, item in ipairs(items) do
        local under = item.heading or ""
        if item.unlikely then under = (under ~= "" and under .. " · " or "") .. "Probably Not for You" end
        if under ~= group and not (group == nil and under == "") then rows[#rows + 1] = heading(under) end
        group = under
        rows[#rows + 1] = self:row(item, update)
    end
    return rows, group
end

local function with(path, name, value)
    local kept = {}
    local address, query = path:match("^([^?]*)%??(.*)$")
    for each in query:gmatch("[^&]+") do
        if not each:find("^" .. name .. "=") and not each:find("^day=") and not each:find("^from=") then kept[#kept + 1] = each end
    end
    if value ~= "" then kept[#kept + 1] = name .. "=" .. value end
    return address .. "?" .. table.concat(kept, "&")
end

-- Shows a list of stories from an address, in place of the one in a menu if there is one.
function Today:showList(title, path, name, menu)
    local found, at, note = self:list(path, name, "Loading " .. title .. "…")
    if not found then return self:explain(at, function() self:showList(title, path, name, menu) end) end
    local items = self.store:overlay(found.items or {}, at)
    local update = function() menu:updateItems(1, true) end
    local rows, group = self:rows(items, update)
    if #rows == 0 then rows[1] = { text = "Nothing here.", select_enabled = false } end

    -- The next page goes on below this one.
    local function add(more)
        if (more or "") == "" then return end
        rows[#rows + 1] = { text = "More…", bold = true, callback = function()
            self:connected(function()
                local further, err = self:get(more, "Loading more…")
                if not further then return self:explain(err) end
                table.remove(rows)
                local added
                added, group = self:rows(self.store:overlay(further.items or {}, os.time()), update, group)
                for _, row in ipairs(added) do rows[#rows + 1] = row end
                add(further.more)
                menu:switchItemTable(nil, rows, -1) -- It stays on the same page.
            end)
        end }
    end
    add(found.more)

    local reload = function(other)
        self:connected(function()
            -- Only the list as it comes is kept.
            self:showList(title, other or path, other == nil and name or nil, menu)
        end)
    end
    local function options()
        local buttons = { { "Refresh", function() reload() end } }
        for _, choice in ipairs(found.choices or {}) do
            local current = ""
            for _, option in ipairs(choice.options) do
                if option.current then current = option.label end
            end
            buttons[#buttons + 1] = { choice.label .. ": " .. current, function()
                local options = {}
                for n, option in ipairs(choice.options) do
                    options[n] = { option.label .. (option.current and " ✓" or ""), function() reload(with(path, choice.name, option.value)) end }
                end
                choose(choice.label, options)
            end }
        end
        if name ~= "top" then
            local hidden = path:find("[?&]unread=1") ~= nil
            buttons[#buttons + 1] = { hidden and "Show Read" or "Hide Read", function() reload(with(path, "unread", hidden and "" or "1")) end }
        end
        choose(title, buttons)
    end
    if menu then
        menu.onLeftButtonTap = options
        menu:switchItemTable(title, rows, nil, nil, note or "")
    else
        menu = newMenu{ title = title, subtitle = note, item_table = rows, onLeftButtonTap = options }
    end
end

function Today:showSubreddits()
    local found, at, note = self:list("/api/subreddits", "subreddits", "Loading subreddits…")
    if not found then return self:explain(at, function() self:showSubreddits() end) end
    local rows = {}
    for _, each in ipairs(found.subreddits or {}) do
        rows[#rows + 1] = {
            text = "r/" .. each.name,
            mandatory = each.unread > 0 and tostring(each.unread) or "",
            callback = function()
                -- A subreddit has only letters, digits and underscores, but this is an address.
                local path = "/api/stories?source=reddit&sub=" .. each.name:gsub("[^%w_]", "")
                self:connected(function() self:showList("r/" .. each.name, path) end)
            end,
        }
    end
    if #rows == 0 then rows[1] = { text = "No subreddits yet.", select_enabled = false } end
    newMenu{ title = "Subreddits", subtitle = note, item_table = rows }
end

function Today:showDownloaded()
    local menu
    local items = {}
    for n, each in ipairs(self.store.threads) do items[n] = self.store:overlay({ each.item }, each.at)[1] end
    local rows = self:rows(items, function() menu:updateItems(1, true) end)
    if #rows == 0 then rows[1] = { text = "Nothing is downloaded. Use Download Threads in Today's menu.", select_enabled = false } end
    menu = newMenu{ title = "Downloaded", item_table = rows }
end

-- Threads

-- An item as its row needs it, for the list of those downloaded. It has no heading there.
local function forList(item)
    local copy = {}
    for key, value in pairs(item) do copy[key] = value end
    copy.heading, copy.unlikely = nil, nil
    return copy
end

function Today:openThread(item, changed)
    run(function()
        local path = item.thread
        if not path:match("^/api/[^%s%c]*$") then return say("Today gave an address that can't be opened.") end
        local thread, body, note
        if NetworkMgr:isConnected() then
            thread, body = self:get(path, "Loading comments…")
            if thread then
                self.store:keepThread(path, body, forList(thread.item), os.time(), self:number("threads_to_keep"))
            elseif body.kind == "stopped" then
                return
            end
        end
        if not thread then
            local copy, at = self.store:thread(path)
            thread = copy and Api.decode(copy)
            if not thread then return self:explain(body or { kind = "offline" }, function() self:openThread(item, changed) end) end
            if body then say(body.message .. "\n\nShowing the last copy.") end
            note = Today.age(at, body)
        end
        self:press(item, "read")
        changed()
        self:showThread(item, thread, changed, note)
    end)
end

function Today:showThread(item, thread, changed, note, ratio)
    UIManager:show(Viewer:new{
        css = render.css,
        font_size = self:number("font_size"),
        html = render.thread(thread, os.time()),
        note = note,
        ratio = ratio,
        title = item.place or "",
        on_link = function(link)
            if link and link:match("^https?://") then showCode(link) end
        end,
        on_menu = function(viewer)
            self:actions(item, changed, { { "Text Size", function()
                self:askNumber("font_size", "Text Size", 12, 36, 1, function()
                    local at = viewer.text:getCurrentRatio()
                    viewer:onClose()
                    self:showThread(item, thread, changed, note, at)
                end)
            end } })
        end,
    })
end

-- Gets the lists and the threads of Top, to be read without Wi-Fi.
function Today:download()
    local progress
    local function step(text)
        if progress then UIManager:close(progress) end
        progress = InfoMessage:new{ text = text .. "\n\nTap to stop." }
        UIManager:show(progress)
        UIManager:forceRePaint()
        return progress
    end
    local limit, started = self:number("threads_to_keep"), os.time()
    local got, missed, stopped, threads = 0, 0, nil, {}
    local lists = { { name = "briefing", title = "Daily Briefing", path = "/api/briefing" }, { name = "subreddits", title = "Subreddits", path = "/api/subreddits" } }
    for _, each in ipairs(kept_lists) do lists[#lists + 1] = each end
    for _, each in ipairs(lists) do
        local value, body = self:get(each.path, step("Getting " .. each.title .. "…"))
        if value then
            self.store:keepList(each.name, body, os.time())
            if each.name == "top" then threads = value.items or {} end
        elseif body.kind ~= "refused" then -- Saved is only there with Karakeep.
            stopped = body
            break
        end
    end
    local wanted = {}
    for _, item in ipairs(threads) do
        if #wanted < limit and (item.thread or ""):match("^/api/[^%s%c]*$") then wanted[#wanted + 1] = item end
    end
    for n, item in ipairs(stopped and {} or wanted) do
        local thread, body = self:get(item.thread, step(("Getting thread %d of %d…\n\n%s"):format(n, #wanted, render.clip(item.title, 100))))
        if thread then
            -- The best are first in Downloaded, and the last to go.
            self.store:keepThread(item.thread, body, forList(thread.item), started - n, limit)
            got = got + 1
        elseif body.kind == "refused" or body.kind == "server" then
            missed = missed + 1
            if missed >= 3 and got == 0 then
                stopped = body
                break
            end
        else
            stopped = body
            break
        end
    end
    UIManager:close(progress)
    local said = ("%d of %d threads are ready to read without Wi-Fi."):format(got, #wanted)
    if stopped then said = (stopped.message or "Stopped.") .. "\n\n" .. said end
    say(said)
end

-- Home

function Today:home(menu)
    local briefing, at, note = self:list("/api/briefing", "briefing", "Loading Today…")
    if not briefing then
        if at.message then say(at.message) end
        if at.kind == "stopped" then return end
        briefing, at, note = {}, os.time(), at.message and "Not Loaded" or "No Wi-Fi"
    end
    local unread = briefing.counts and briefing.counts.unread or {}
    local sources = unread.by_source or {}
    local counts = { top = unread.total, hn = sources.hn, reddit = sources.reddit, saved = briefing.counts and briefing.counts.saved }
    local function count(n) return (n or 0) > 0 and tostring(n) or "" end
    local rows = {}
    for _, each in ipairs(kept_lists) do
        rows[#rows + 1] = { text = each.title, bold = true, mandatory = count(counts[each.name]), callback = function()
            run(function() self:showList(each.title, each.path, each.name) end)
        end }
        if each.name == "reddit" then
            rows[#rows + 1] = { text = "Subreddits", bold = true, callback = function() run(function() self:showSubreddits() end) end }
        end
    end
    rows[#rows + 1] = { text = "Downloaded", bold = true, mandatory_func = function() return count(#self.store.threads) end, callback = function() self:showDownloaded() end }

    local day = briefing.day or {}
    local held = {}
    if (day.weather or "") ~= "" then held[1] = day.weather end
    for _, list in ipairs{ day.events or {}, day.reminders or {} } do
        for _, each in ipairs(list) do held[#held + 1] = each end
    end
    if #held > 0 then
        rows[#rows + 1] = heading("Your Day")
        for _, each in ipairs(held) do rows[#rows + 1] = { text = each, select_enabled = false } end
    end
    local points = briefing.briefing and briefing.briefing.points or {}
    if #points > 0 then rows[#rows + 1] = heading("Daily Briefing") end
    self.store:overlay(points, at)
    for _, point in ipairs(points) do
        -- The briefing has no addresses of threads, which a story on Hacker News or Reddit has at the same path here.
        point.thread = self.threadOf(point)
        local row = self:row(point, function() menu:updateItems(1, true) end)
        local show = row.show
        row.show = function()
            show()
            row.text = point.text
        end
        row.show()
        rows[#rows + 1] = row
    end

    local function options()
        local buttons = {
            { "Refresh", function() self:connected(function() self:home(menu) end) end },
            { "Download Threads", function() self:connected(function()
                self:send()
                self:download()
            end) end },
        }
        if #self.store.pending > 0 then
            buttons[#buttons + 1] = { ("Send Presses (%d)"):format(#self.store.pending), function() self:connected(function() self:send(true) end) end }
        end
        buttons[#buttons + 1] = { ("Threads to Keep: %d"):format(self:number("threads_to_keep")), function()
            self:askNumber("threads_to_keep", "Threads to Keep", 5, 100, 5, function() self.store:prune(self:number("threads_to_keep")) end)
        end }
        buttons[#buttons + 1] = { "Server & Cloudflare Access", function()
            self:askServer(function() self:connected(function() self:home(menu) end) end)
        end }
        choose("Today", buttons)
    end
    if menu then
        menu.onLeftButtonTap = options
        menu:switchItemTable("Today", rows, nil, nil, note or "")
    else
        menu = newMenu{ title = "Today", subtitle = note, item_table = rows, onLeftButtonTap = options }
    end
    if NetworkMgr:isConnected() then self:send() end
end

-- The address of the thread of a story from its discussion's, or "".
function Today.threadOf(item)
    local address = item.discussion_url or ""
    local story = address:match("^https://news%.ycombinator%.com/item%?id=(%d+)$")
    if story then return "/api/item?id=" .. story end
    local post = item.source == "reddit" and address:match("^https?://[^/]+(/r/[^/%s]+/comments/[^%s?#]+)")
    return post and "/api" .. post or ""
end

function Today:onTodayOpen()
    local ready, err = self:load()
    if ready then
        run(function() self:home() end)
    elseif not self.settings then
        say(err)
    elseif (self.settings:readSetting("address") or "") == "" then
        self:askServer(function() self:onTodayOpen() end)
    else
        say(err)
        self:askServer(function() self:onTodayOpen() end)
    end
    return true
end

return Today
