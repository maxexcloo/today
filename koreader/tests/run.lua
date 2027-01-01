-- Runs every test in this folder inside KOReader, with its real widgets but no screen, input or network.
local here = arg[1]
require("setupkoenv")
require("dbg"):turnOff()
local logger = require("logger")
logger:setLevel(logger.levels.warn)

local DataStorage = require("datastorage")
G_defaults = require("luadefaults"):open(DataStorage:getDataDir() .. "/defaults.lua")
G_reader_settings = require("luasettings"):open(DataStorage:getDataDir() .. "/settings.reader.lua")
require("ffi/framebuffer").dummy = true
local Device = require("device")
Device.screen:init()
require("document/canvascontext"):init(Device)
Device.input.dummy = true

package.path = package.path .. ";" .. os.getenv("TODAY_PLUGIN") .. "/?.lua;" .. here .. "/?.lua"

local failed, ran = 0, 0

-- Runs one test, and goes on after one that fails.
function test(name, check)
    ran = ran + 1
    local ok, err = xpcall(check, debug.traceback)
    if not ok then
        failed = failed + 1
        print("FAILED " .. name .. "\n" .. tostring(err))
    end
end

local function show(value)
    return type(value) == "table" and require("dump")(value) or tostring(value)
end

local function same(x, y)
    if x == y or type(x) ~= "table" or type(y) ~= "table" then return x == y end
    for key in pairs(x) do if not same(x[key], y[key]) then return false end end
    for key in pairs(y) do if x[key] == nil then return false end end
    return true
end

function expect(got, want)
    if not same(got, want) then error("got " .. show(got) .. ", want " .. show(want), 2) end
end

-- Whether a text has another in it, as it is.
function has(text, part)
    if not tostring(text):find(part, 1, true) then error(show(part) .. " isn't in " .. show(text), 2) end
end

function hasnt(text, part)
    if tostring(text):find(part, 1, true) then error(show(part) .. " is in " .. show(text), 2) end
end

for _, name in ipairs{ "api_test", "tls_test", "store_test", "render_test", "plugin_test" } do require(name) end
print(("%d tests, %d failed"):format(ran, failed))
os.exit(failed == 0 and 0 or 1)
