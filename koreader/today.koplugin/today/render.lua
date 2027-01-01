-- Turns stories and threads into the lines and pages that KOReader shows.
local util = require("util")

local render = { deep = 5 } -- Comments go no further in than this.

local function plural(n, word)
    return ("%d %s%s"):format(n, word, n == 1 and "" or "s")
end

-- The time of a stamp such as 2026-01-02T03:04:05Z, by the days since 1970, or nil.
function render.time(stamp)
    local y, m, d, hour, minute, second = tostring(stamp or ""):match("^(%d+)-(%d+)-(%d+)T(%d+):(%d+):(%d+)Z$")
    if not y then return end
    y, m, d = tonumber(y), tonumber(m), tonumber(d)
    if m <= 2 then y, m = y - 1, m + 12 end -- So that a leap day ends its year.
    local days = 365 * y + math.floor(y / 4) - math.floor(y / 100) + math.floor(y / 400) + math.floor((153 * (m - 3) + 2) / 5) + d - 719469
    return days * 86400 + hour * 3600 + minute * 60 + second
end

function render.ago(time, now)
    local seconds = math.max(0, now - time)
    for _, unit in ipairs{ { 86400, "Day" }, { 3600, "Hour" }, { 60, "Minute" } } do
        if seconds >= unit[1] then return plural(math.floor(seconds / unit[1]), unit[2]) .. " Ago" end
    end
    return "Just Now"
end

-- The start of a text, without cutting a letter in two.
function render.clip(text, most)
    if #text <= most then return text end
    while most > 0 and text:byte(most + 1) >= 0x80 and text:byte(most + 1) < 0xC0 do most = most - 1 end
    return text:sub(1, most) .. "…"
end

local function details(item)
    local parts = {}
    if (item.place or "") ~= "" then parts[#parts + 1] = item.place end
    if (item.flair or "") ~= "" then parts[#parts + 1] = item.flair end
    if (item.points or 0) ~= 0 then parts[#parts + 1] = plural(item.points, "Point") end
    if (item.comments or 0) ~= 0 then parts[#parts + 1] = plural(item.comments, "Comment") end
    return parts
end

-- A story in a list, in one run of text as menus have no lines of their own.
function render.line(item)
    local parts = details(item)
    table.insert(parts, 1, render.clip(item.title, 160))
    return table.concat(parts, " · ")
end

-- The marks at the end of its row.
function render.marks(item)
    return (item.saved and "★" or "") .. (item.read and "✓" or "")
end

-- Bodies are sanitised by the server. Pictures aren't fetched here, so they are only named.
local function body(html)
    return (html:gsub("<img[^>]*>", "[Picture]"))
end

render.css = [[
@page { margin: 0; }
body { margin: 0; padding: 0; line-height: 1.3; }
h1 { font-size: 1.3em; margin: 0 0 0.2em 0; }
p { margin: 0 0 0.5em 0; }
ul, ol { margin: 0 0 0.5em 0; padding: 0 0 0 1.2em; }
blockquote { margin: 0 0 0.5em 0; padding: 0 0 0 0.6em; border-left: 2px solid #888888; }
pre { margin: 0 0 0.5em 0; font-size: 0.8em; white-space: pre-wrap; }
a { color: black; text-decoration: underline; }
.about { font-size: 0.8em; margin: 0 0 0.3em 0; }
.summary { margin: 0.6em 0; padding: 0.4em; border: 1px solid #888888; }
.comment { margin-top: 0.7em; padding-left: 0.5em; border-left: 2px solid #888888; }
.d0 { padding-left: 0; border-left: 0 solid white; }
.d1 { margin-left: 0.3em; } .d2 { margin-left: 1.1em; } .d3 { margin-left: 1.9em; } .d4 { margin-left: 2.7em; } .d5 { margin-left: 3.5em; }
]]

-- The comments one after another rather than in each other. Past the deepest indent, each says whom it answers instead.
local function comments(replies, depth, parent, now, out)
    for _, each in ipairs(replies) do
        local about = { "<b>" .. util.htmlEscape(each.author or "") .. "</b>" }
        if each.poster then about[1] = about[1] .. " (OP)" end
        if depth > render.deep then about[#about + 1] = "to " .. util.htmlEscape(parent) end
        if (each.points or 0) ~= 0 then about[#about + 1] = plural(each.points, "Point") end
        local at = render.time(each.at)
        if at then about[#about + 1] = render.ago(at, now) end
        out[#out + 1] = ('<div class="comment d%d"><p class="about">%s</p>%s</div>'):format(
            math.min(depth, render.deep), table.concat(about, " · "), body(each.body or ""))
        comments(each.replies or {}, depth + 1, each.author or "", now, out)
    end
end

-- A thread as HTML: the post, any summary, then the comments.
function render.thread(thread, now)
    local item = thread.item
    local about = details(item)
    local at = render.time(item.at)
    if at then about[#about + 1] = render.ago(at, now) end
    local out = {
        "<h1>" .. util.htmlEscape(item.title) .. "</h1>",
        '<p class="about">' .. util.htmlEscape(table.concat(about, " · ")) .. "</p>",
        body(thread.body or ""),
    }
    if (thread.summary or "") ~= "" then
        out[#out + 1] = '<div class="summary"><p class="about"><b>Summary</b></p>' .. util.htmlEscape(thread.summary) .. "</div>"
    end
    if #(thread.replies or {}) == 0 then out[#out + 1] = "<p>No comments yet.</p>" end
    comments(thread.replies or {}, 0, "", now, out)
    return table.concat(out, "\n")
end

return render
