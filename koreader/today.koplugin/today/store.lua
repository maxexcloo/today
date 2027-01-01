-- What is kept on the device: the last lists and threads read, and presses that the server is still to be sent.
local LuaSettings = require("luasettings")
local lfs = require("libs/libkoreader-lfs")
local util = require("util")

local Store = {}
Store.__index = Store

function Store.open(dir)
    if lfs.attributes(dir, "mode") ~= "directory" then assert(lfs.mkdir(dir)) end
    local state = LuaSettings:open(dir .. "/state.lua")
    return setmetatable({
        dir = dir,
        state = state,
        lists = state:readSetting("lists", {}), -- When each was read, by name.
        marks = state:readSetting("marks", {}), -- The last presses, by item, which older copies don't have.
        pending = state:readSetting("pending", {}), -- Those to be sent, the oldest first.
        threads = state:readSetting("threads", {}), -- Those kept, the newest first.
    }, Store)
end

function Store:flush() self.state:flush() end

function Store:write(name, body)
    local path = self.dir .. "/" .. name
    local ok, err = util.writeToFile(body, path .. ".new")
    if ok then ok, err = os.rename(path .. ".new", path) end
    return ok, err
end

function Store:readFile(name)
    local file = io.open(self.dir .. "/" .. name, "rb")
    if not file then return end
    local body = file:read("*a")
    file:close()
    return body
end

function Store:keepList(name, body, now)
    if self:write(name .. ".json", body) then
        self.lists[name] = now
        self:flush()
    end
end

-- The last copy of a list and when it was read, or nil.
function Store:list(name)
    local body = self.lists[name] and self:readFile(name .. ".json")
    if body then return body, self.lists[name] end
end

function Store:find(path)
    for n, each in ipairs(self.threads) do
        if each.path == path then return each, n end
    end
end

-- Keeps a thread by its address, and only as many as the limit, without the oldest.
function Store:keepThread(path, body, item, now, limit)
    local kept, n = self:find(path)
    if kept then
        table.remove(self.threads, n)
    else
        local last = self.state:readSetting("last_file") or 0
        self.state:saveSetting("last_file", last + 1)
        kept = { file = ("thread-%d.json"):format(last + 1), path = path }
    end
    if not self:write(kept.file, body) then
        os.remove(self.dir .. "/" .. kept.file)
        self:flush()
        return false
    end
    kept.at, kept.item = now, item
    table.insert(self.threads, kept)
    table.sort(self.threads, function(x, y) return x.at > y.at end)
    self:prune(limit)
    return true
end

function Store:prune(limit)
    while #self.threads > limit do
        os.remove(self.dir .. "/" .. table.remove(self.threads).file)
    end
    self:flush()
end

function Store:thread(path)
    local kept = self:find(path)
    local body = kept and self:readFile(kept.file)
    if body then return body, kept.at end
end

-- What an item goes by: its ID, or its address when it has none.
function Store.key(item) return item.id and ("id " .. ("%d"):format(item.id)) or "url " .. item.url end

local kinds = { read = "read", skip = "read", unread = "read", save = "saved", unsave = "saved" }
local after = { read = true, skip = true, unread = false, save = true, unsave = false }

-- Notes a press for the server to be sent, in place of an earlier one that it undoes or repeats, and shows it on the item.
function Store:press(item, action, now)
    local key, kind = Store.key(item), kinds[action]
    for n = #self.pending, 1, -1 do
        local each = self.pending[n]
        if each.key == key and kinds[each.action] == kind then
            if each.action == "read" and action == "skip" then action = "read" end -- It was opened, which says more.
            table.remove(self.pending, n)
        end
    end
    table.insert(self.pending, { action = action, id = item.id, key = key, source = item.source, title = item.title, url = item.url })
    local mark = self.marks[key] or {}
    mark[kind], mark.at = after[action], now
    self.marks[key] = mark
    item[kind] = after[action]
    for each, old in pairs(self.marks) do -- A copy this old is no use either.
        if now - old.at > 30 * 24 * 3600 then self.marks[each] = nil end
    end
    self:flush()
end

-- The address and form that send a press.
function Store.request(press)
    local action, form = press.action, {}
    if action == "save" or action == "unsave" then
        form.value = action == "save" and "1" or "0"
        action = "save"
    end
    if not press.id then form.source, form.url = press.source, press.url end
    return ("/item/%d/%s"):format(press.id or 0, action), form
end

-- Takes out a press that was sent, or that the server won't ever take, unless another has replaced it.
function Store:settle(press, refused)
    for n, each in ipairs(self.pending) do
        if each.key == press.key and each.action == press.action then
            table.remove(self.pending, n)
            if refused then self.marks[press.key] = nil end
            break
        end
    end
    self:flush()
end

-- Shows on items read at a time the presses made since, and those the server is still to be sent.
function Store:overlay(items, at)
    local waiting = {}
    for _, press in ipairs(self.pending) do waiting[press.key .. kinds[press.action]] = true end
    for _, item in ipairs(items) do
        local key = Store.key(item)
        local mark = self.marks[key]
        for _, kind in ipairs(mark and { "read", "saved" } or {}) do
            if mark[kind] ~= nil and (mark.at >= at or waiting[key .. kind]) then item[kind] = mark[kind] end
        end
    end
    return items
end

return Store
