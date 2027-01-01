local render = require("today/render")

local now = render.time("2026-03-01T12:00:00Z")

test("times are read", function()
    expect(render.time("1970-01-01T00:00:00Z"), 0)
    expect(render.time("2000-02-29T00:00:01Z"), 951782401)
    expect(now, 1772366400)
    expect(render.time(nil), nil)
    expect(render.time("yesterday"), nil)
    expect(render.ago(now - 30, now), "Just Now")
    expect(render.ago(now - 60, now), "1 Minute Ago")
    expect(render.ago(now - 7200, now), "2 Hours Ago")
    expect(render.ago(now - 86400 * 3, now), "3 Days Ago")
    expect(render.ago(now + 60, now), "Just Now")
end)

test("a story is one line", function()
    expect(render.line{ title = "A story", place = "r/one", flair = "NSFW", points = 1, comments = 20 }, "A story · r/one · NSFW · 1 Point · 20 Comments")
    expect(render.line{ title = "A story" }, "A story")
    expect(render.line{ title = ("é"):rep(100) }, ("é"):rep(80) .. "…")
    expect({ render.marks{}, render.marks{ read = true, saved = true } }, { "", "★✓" })
end)

-- A thread whose comments each answer the one before.
local function deep(levels)
    local replies = {}
    for n = levels, 1, -1 do replies = { { author = "user" .. n, body = "<p>Level " .. n .. "</p>", replies = replies } } end
    return { item = { title = "Deep" }, replies = replies }
end

test("a thread has its post, summary and comments", function()
    local html = render.thread({
        item = { title = "Why <b>?", place = "example.com", points = 3, comments = 2, at = "2026-03-01T10:00:00Z" },
        body = '<p>Post</p><img src="https://a.example/x.png" alt="a &gt; b">',
        summary = "They <disagree>.",
        replies = { { author = "a<b", body = "<p>First</p>", at = "2026-03-01T11:00:00Z", points = 5, replies = { { author = "op", poster = true, body = "<p>Second</p>" } } } },
    }, now)
    has(html, "<h1>Why &lt;b&gt;?</h1>")
    has(html, "example.com · 3 Points · 2 Comments · 2 Hours Ago")
    has(html, "<p>Post</p>[Picture]")
    has(html, "They &lt;disagree&gt;.")
    has(html, '<div class="comment d0"><p class="about"><b>a&lt;b</b> · 5 Points · 1 Hour Ago</p><p>First</p></div>')
    has(html, '<div class="comment d1"><p class="about"><b>op</b> (OP)</p><p>Second</p></div>')
    hasnt(render.thread({ item = { title = "A" }, replies = {} }, now), "Summary")
    has(render.thread({ item = { title = "A" } }, now), "No comments yet.")
end)

test("deep comments stop going in, and say whom they answer", function()
    local html = render.thread(deep(40), now)
    has(html, '<div class="comment d5"><p class="about"><b>user6</b></p>')
    has(html, '<div class="comment d5"><p class="about"><b>user40</b> · to user39</p><p>Level 40</p></div>')
    hasnt(html, "d6")
end)

test("KOReader lays threads out in pages", function()
    local Screen = require("device").screen
    local function pages(thread, size)
        local viewer = require("today/viewer"):new{ css = render.css, font_size = size, html = render.thread(thread, now), title = "Test" }
        local n = viewer.text.htmlbox_widget.page_count
        viewer:free()
        return n
    end
    expect(pages({ item = { title = "A" }, replies = {} }, 20), 1)
    local long = deep(200)
    local few = pages(long, 14)
    if few < 2 or pages(long, 28) <= few then error("larger text takes no more pages than " .. few) end
    expect(Screen:getWidth() > 0, true)
end)
