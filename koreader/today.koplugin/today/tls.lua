-- Connections that are checked before anything is sent. KOReader up to 2026.07.1 accepts any certificate, which would
-- give the Access secret to whoever answers, so this checks who issued it and which host it is for.
local tls = {
    cafile = "data/ca-bundle.crt", -- KOReader's own, from the folder it runs in.
    WRONG_HOST = "certificate is for another host",
}

-- Whether a name in a certificate covers a host. A wildcard stands for one label, and only the first.
function tls.covers(name, host)
    name, host = name:lower(), host:lower()
    if name:sub(1, 2) == "*." then
        local rest = host:match("^[^.]+(%..+)$")
        return rest ~= nil and rest:find(".", 2, true) ~= nil and rest == name:sub(2)
    end
    return name == host
end

-- Whether a certificate is for a host, by its alternative names only, as browsers go by.
function tls.matches(certificate, host)
    local names = certificate and (certificate:extensions() or {})["2.5.29.17"]
    for _, name in ipairs(names and names.dNSName or {}) do
        if tls.covers(name, host) then return true end
    end
    return false
end

-- What LuaSocket makes its connection to a host with. Connecting fails, with nothing sent, unless it is that host.
function tls.create(host)
    return function()
        local connection = require("ssl.https").tcp{ verify = "peer", cafile = tls.cafile }()
        local connect = connection.connect
        function connection:connect(...)
            local ok, err = connect(self, ...)
            if not ok then return nil, err end
            if not tls.matches(self.sock:getpeercertificate(), host) then return nil, tls.WRONG_HOST end
            return 1
        end
        return connection
    end
end

return tls
