local Api = require("today/api")
local tls = require("today/tls")

local port = os.getenv("TODAY_PORT")

local function ask(host, path, method, form)
    local api = assert(Api.new{ address = "https://" .. host .. ":" .. port, access_client_id = "id.access", access_client_secret = "hidden-secret" })
    return api:read(api:send(method or "GET", path, form))
end

-- How many requests the server had, which tells whether any header left.
local function reached()
    return ask("localhost", "/reached").reached
end

local function trusting(cafile, check)
    local usual = tls.cafile
    tls.cafile = cafile
    local ok, err = pcall(check)
    tls.cafile = usual
    if not ok then error(err, 0) end
end

test("names cover hosts", function()
    for _, each in ipairs{
        { "today.example", "today.example", true }, { "Today.Example", "today.example", true }, { "*.today.example", "a.today.example", true },
        { "*.today.example", "today.example", false }, { "*.today.example", "a.b.today.example", false }, { "*.example", "today.example", false },
        { "example", "today.example", false }, { "*", "today", false }, { "today.example", "nottoday.example", false },
    } do
        if tls.covers(each[1], each[2]) ~= each[3] then error(each[1] .. " and " .. each[2]) end
    end
    expect(tls.matches(nil, "a"), false)
    expect(tls.matches({ extensions = function() return {} end }, "a"), false)
end)

test("a server is only sent anything once its certificate is right", function()
    local kind = function(host) return select(2, ask(host, "/secret")).kind end
    expect(kind("localhost"), "certificate") -- KOReader's own list of authorities doesn't have the test's.
    trusting("no-such-file", function() expect(select(2, ask("localhost", "/secret")) ~= nil, true) end)
    trusting(os.getenv("TODAY_CA"), function()
        expect(reached(), 0)
        expect(kind("127.0.0.1"), "certificate") -- Its certificate is only for localhost.
        expect(reached(), 0)
        expect(ask("localhost", "/api/briefing"), { id = "id.access", path = "/api/briefing" })
        expect(reached(), 1)
    end)
end)

test("a redirect is an answer, not somewhere to go", function()
    trusting(os.getenv("TODAY_CA"), function()
        local before = reached()
        expect(select(2, ask("localhost", "/away")).kind, "redirect")
        expect(reached(), before + 1)
    end)
end)

test("a press has no browser's headers", function()
    trusting(os.getenv("TODAY_CA"), function()
        expect(ask("localhost", "/item/1/save", "POST", { value = "1" }), { form = "value=1", headers = { ["Sec-Fetch-Dest"] = "empty" } })
    end)
end)
