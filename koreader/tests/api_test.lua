local Api = require("today/api")
local socketutil = require("socketutil")

local address = "https://today.example"

local function api(settings)
    return assert(Api.new(settings or { address = address, access_client_id = "id.access", access_client_secret = "hidden-secret" }))
end

-- Sends a request to a made-up server, and gives what it was sent.
local function sent(settings, method, path, form)
    local seen
    local each = api(settings)
    each.request = function(request)
        seen = request
        local body = {}
        while request.source do
            local part = request.source()
            if not part then break end
            body[#body + 1] = part
        end
        seen.body = table.concat(body)
        request.sink('{"ok":true}')
        return 1, 200, { ["content-type"] = "application/json; charset=utf-8" }, "HTTP/1.1 200 OK"
    end
    each:send(method, path, form)
    return seen
end

test("settings are checked", function()
    local function refused(settings, why)
        local checked, err = Api.check(settings)
        expect(checked, nil)
        has(err, why)
        hasnt(err, "hidden")
    end
    refused({}, "Enter the address")
    for _, each in ipairs{ "today.example", "ftp://today.example", "https://today.example/path", "https://me:hidden@today.example", "https://today.example:", "https://today.example?x", "https://a b" } do
        refused({ address = each }, "must be like")
    end
    refused({ address = address, access_client_id = "id" }, "both")
    refused({ address = address, access_client_secret = "hidden" }, "both")
    refused({ address = address, access_client_id = "id", access_client_secret = "hidden\r\nHost: elsewhere" }, "character")
    refused({ address = "http://today.example", access_client_id = "id", access_client_secret = "hidden" }, "https://")

    expect(Api.check{ address = " https://today.example:8443/ ", access_client_id = "CF-Access-Client-Id: id.access", access_client_secret = "CF-Access-Client-Secret: abc\n" },
        { address = "https://today.example:8443", host = "today.example", id = "id.access", secret = "abc", secure = true })
    expect(Api.check{ address = "http://192.0.2.1:8080" }.secure, false)
end)

test("the Access headers are sent, and redirects are never followed", function()
    local request = sent(nil, "GET", "/api/briefing")
    expect(request.url, "https://today.example/api/briefing")
    expect(request.method, "GET")
    expect(request.redirect, false)
    expect(type(request.create), "function")
    expect(request.headers, { accept = "application/json", ["cf-access-client-id"] = "id.access", ["cf-access-client-secret"] = "hidden-secret" })
    expect(sent({ address = address }, "GET", "/api/briefing").headers, { accept = "application/json" })
    expect(sent({ address = "http://192.0.2.1" }, "GET", "/").create, nil)
end)

test("a press is sent as a form", function()
    local request = sent(nil, "POST", "/item/0/save", { value = "1" })
    expect(request.body, "value=1")
    expect(request.headers["content-length"], "7")
    expect(request.headers["sec-fetch-dest"], "empty")
    expect(request.headers.origin, nil)
    has(sent(nil, "POST", "/item/0/read", { url = "https://a.example/?b=1&c=2" }).body, "url=https%3a%2f%2fa%2eexample%2f%3fb%3d1%26c%3d2")
end)

test("only a path can be asked for", function()
    for _, each in ipairs{ "https://elsewhere.example/", "@elsewhere.example", "", "/a b", "/a\r\nHost: b" } do
        expect(pcall(function() api():send("GET", each) end), false)
    end
end)

local function read(answer, settings)
    local value, err = api(settings):read(answer)
    if err then
        expect(value, nil)
        hasnt(err.message, "hidden")
        return err.kind, err.message
    end
    return value
end

local function json(code, body) return { code = code, body = body, type = "application/json; charset=utf-8" } end

test("answers are read", function()
    expect(read(json(200, '{"items":[{"id":null,"title":"A"}],"more":""}')), { items = { { title = "A" } }, more = "" })
    expect(read{ code = 204, body = "" }, {})
    expect(read(json(200, "[")), "server")
    expect(read{ code = 200, body = "<html>", type = "text/html" }, "server")
end)

test("Access is named when it refuses", function()
    local login = { code = 302, body = "", location = "https://team.cloudflareaccess.com/cdn-cgi/access/login/today.example?kid=hidden" }
    local kind, message = read(login)
    expect(kind, "access")
    has(message, "Cloudflare Access refused")
    kind, message = read(login, { address = address })
    expect(kind, "access")
    has(message, "service token")
    expect(read{ code = 403, body = "hidden", type = "text/html" }, "access")
    kind, message = read{ code = 301, body = "", location = "https://elsewhere.example/hidden" }
    expect(kind, "redirect")
    has(message, "wasn't followed")
end)

test("failures are named", function()
    local kind, message = read(json(502, [[{"error":"The comments didn't load. Try again shortly."}]]))
    expect(kind, "server")
    has(message, "The comments didn't load")
    expect(read{ code = 530, body = "<html>", type = "text/html" }, "server")
    expect(read{ code = 429, body = "" }, "server")
    expect(read(nil), "server")
    expect(read(json(404, '{"error":"Not found"}')), "refused")
    has(select(2, read{ code = 404, body = "404 page not found", type = "text/plain" }), "newer version")
    has(select(2, read{ code = 409, body = "" }), "Karakeep")
    expect(read{ code = 400, body = "" }, "refused")
end)

test("no answer is named", function()
    for reason, want in pairs{
        ["Temporary failure in name resolution"] = "offline",
        ["host or service not provided, or not known"] = "offline",
        ["Network is unreachable"] = "offline",
        ["connection refused"] = "server",
        [socketutil.TIMEOUT_CODE] = "server",
        [socketutil.SINK_TIMEOUT_CODE] = "server",
        ["certificate verify failed"] = "certificate",
        ["certificate is for another host"] = "certificate",
    } do
        local each = api()
        each.request = function() return nil, reason end
        expect(read(each:send("GET", "/")), want)
    end
end)
