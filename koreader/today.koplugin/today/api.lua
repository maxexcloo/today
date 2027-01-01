-- Asks the Today server, and says plainly what went wrong when it can't.
local http = require("socket.http")
local ltn12 = require("ltn12")
local rapidjson = require("rapidjson")
local socket = require("socket")
local socketutil = require("socketutil")
local url = require("socket.url")
local tls = require("today/tls")

local Api = { request = http.request }
Api.__index = Api

local function trim(text)
    return (tostring(text or ""):gsub("^%s+", ""):gsub("%s+$", ""))
end

-- The settings as they are used, or nil and what is wrong with them. It never quotes the secret.
function Api.check(settings)
    local address = trim(settings.address):gsub("/+$", "")
    -- They are often copied with the names of their headers.
    local id = trim(settings.access_client_id):gsub("^[Cc][Ff]%-[Aa]ccess%-[Cc]lient%-[Ii][Dd]:%s*", "")
    local secret = trim(settings.access_client_secret):gsub("^[Cc][Ff]%-[Aa]ccess%-[Cc]lient%-[Ss]ecret:%s*", "")
    if address == "" then return nil, "Enter the address of your Today server in Settings." end
    local scheme, host, port = address:match("^(https?)://([%w%.%-]+)(:?%d*)$")
    if not host or port == ":" or port ~= "" and port:sub(1, 1) ~= ":" then
        return nil, "The address must be like https://today.example, without a path."
    end
    if (id == "") ~= (secret == "") then return nil, "Cloudflare Access needs both the client ID and the secret." end
    if id:find("[^%w%.%-_]") or secret:find("[^%w%.%-_]") then
        return nil, "The Cloudflare Access client ID or secret has a character that it can't have."
    end
    if secret ~= "" and scheme ~= "https" then
        return nil, "With Cloudflare Access, the address must start with https://, so that the secret stays private."
    end
    return { address = address, host = host, id = id, secret = secret, secure = scheme == "https" }
end

function Api.new(settings)
    local checked, err = Api.check(settings)
    if not checked then return nil, err end
    return setmetatable(checked, Api)
end

-- Sends one request and gives what came back as a plain table, which can cross from a subprocess. Redirects are never
-- followed, so the headers only ever go to the address in the settings.
function Api:send(method, path, form)
    assert(path:match("^/[^%s%c]*$"), "not a path")
    local headers = { ["accept"] = "application/json" }
    if self.secret ~= "" then
        headers["cf-access-client-id"] = self.id
        headers["cf-access-client-secret"] = self.secret
    end
    local body = {}
    local request = { method = method, redirect = false, url = self.address .. path }
    if method == "POST" then
        local fields = {}
        for name, value in pairs(form or {}) do
            fields[#fields + 1] = url.escape(name) .. "=" .. url.escape(value)
        end
        local sent = table.concat(fields, "&")
        headers["content-length"] = tostring(#sent)
        headers["content-type"] = "application/x-www-form-urlencoded"
        headers["sec-fetch-dest"] = "empty" -- It answers without a page to go to, as it does for its own script.
        request.source = ltn12.source.string(sent)
    end
    request.headers = headers
    if self.secure then request.create = tls.create(self.host) end
    socketutil:set_timeout(socketutil.LARGE_BLOCK_TIMEOUT, socketutil.FILE_TOTAL_TIMEOUT)
    request.sink = socketutil.table_sink(body)
    local code, answered = socket.skip(1, self.request(request))
    socketutil:reset_timeout()
    if type(code) ~= "number" or not answered then return { failure = tostring(code) } end
    return { code = code, body = table.concat(body), location = answered.location, type = answered["content-type"] }
end

-- JSON's null is a value of its own here, which would count as true.
local function plain(value)
    if value == rapidjson.null then return nil end
    if type(value) == "table" then
        for key, each in pairs(value) do value[key] = plain(each) end
    end
    return value
end

function Api.decode(body)
    local ok, value = pcall(rapidjson.decode, body)
    if ok and type(value) == "table" then return plain(value) end
end

local offline = {
    "name resolution", "not known", "no address", "nodename", "unreachable", "No route", "host not found",
}
local slow = { [socketutil.TIMEOUT_CODE] = true, [socketutil.SSL_HANDSHAKE_CODE] = true, [socketutil.SINK_TIMEOUT_CODE] = true, wantwrite = true }

local function unanswered(reason)
    for _, each in ipairs(offline) do
        if reason:find(each, 1, true) then
            return { kind = "offline", message = "The server can't be found. Check that Wi-Fi has internet access, and the address in Settings." }
        end
    end
    if slow[reason] then return { kind = "server", message = "The server took too long to answer. Try again shortly." } end
    if reason:find("certificate", 1, true) then
        return { kind = "certificate", message = "The server's certificate isn't valid for this address, so nothing was sent to it. Check the address, and the date on this device." }
    end
    return { kind = "server", message = "The server can't be reached. Try again shortly." }
end

-- What an answer holds, or nil and an error with a kind and a message. A kind of refused is for good, unlike the rest.
function Api:read(answer)
    if not answer then return nil, { kind = "server", message = "The request stopped before it finished. Try again." } end
    if answer.failure then return nil, unanswered(answer.failure) end
    local code = answer.code
    if code >= 300 and code < 400 or code == 401 or code == 403 then
        local location = answer.location or ""
        local login = location:find("cloudflareaccess.com", 1, true) or location:find("/cdn-cgi/access/", 1, true)
        if not login and code < 400 then
            return nil, { kind = "redirect", message = "The server sends this on to another address, which wasn't followed. Check the address in Settings." }
        end
        local message = "Cloudflare Access refused the client ID and secret. Check them in Settings, and that the token hasn't expired."
        if self.secret == "" then message = "Cloudflare Access asks for a sign-in. Add a service token's client ID and secret in Settings." end
        if not login then message = ("The server refused this (%d). If it is behind Cloudflare Access, check the client ID and secret in Settings."):format(code) end
        return nil, { kind = "access", message = message }
    end
    if code == 204 then return {} end
    local value = (answer.type or ""):find("application/json", 1, true) and Api.decode(answer.body)
    if code == 200 then
        if value then return value end
        return nil, { kind = "server", message = "The answer isn't from Today. Check the address in Settings." }
    end
    local said = value and type(value.error) == "string" and value.error
    if code >= 500 then
        return nil, { kind = "server", message = ("The server failed (%d). %s"):format(code, said or "Try again shortly.") }
    elseif code == 408 or code == 429 then
        return nil, { kind = "server", message = "The server is busy. Try again shortly." }
    elseif code == 409 then
        return nil, { kind = "refused", message = "A Karakeep list holds this, so it stays saved." }
    elseif code == 404 then
        return nil, { kind = "refused", message = said and "Today doesn't have this any more." or "This server doesn't have this. It may need a newer version of Today." }
    end
    return nil, { kind = "refused", message = ("The server refused this (%d). %s"):format(code, said or "") }
end

return Api
