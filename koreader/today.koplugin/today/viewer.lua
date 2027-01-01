-- A full page of HTML with a title, which is read a screen at a time.
local Blitbuffer = require("ffi/blitbuffer")
local CenterContainer = require("ui/widget/container/centercontainer")
local Device = require("device")
local FrameContainer = require("ui/widget/container/framecontainer")
local Geom = require("ui/geometry")
local GestureRange = require("ui/gesturerange")
local InputContainer = require("ui/widget/container/inputcontainer")
local ScrollHtmlWidget = require("ui/widget/scrollhtmlwidget")
local Size = require("ui/size")
local TitleBar = require("ui/widget/titlebar")
local UIManager = require("ui/uimanager")
local VerticalGroup = require("ui/widget/verticalgroup")
local BD = require("ui/bidi")
local Screen = Device.screen

local Viewer = InputContainer:extend{
    covers_fullscreen = true,
    css = nil,
    font_size = 20,
    html = nil,
    note = nil, -- What is beside the page's number, such as how old a copy is.
    on_link = nil,
    on_menu = nil,
    ratio = 0, -- How far through to open it.
    title = "",
}

function Viewer:init()
    self.dimen = Geom:new{ x = 0, y = 0, w = Screen:getWidth(), h = Screen:getHeight() }
    self.title_bar = TitleBar:new{
        width = self.dimen.w,
        fullscreen = true,
        with_bottom_line = true,
        title = self.title,
        subtitle = " ",
        left_icon = "appbar.menu",
        left_icon_tap_callback = function() self.on_menu(self) end,
        close_callback = function() self:onClose() end,
        show_parent = self,
    }
    local height = self.dimen.h - self.title_bar:getHeight()
    self.text = ScrollHtmlWidget:new{
        html_body = self.html,
        css = self.css,
        default_font_size = Screen:scaleBySize(self.font_size),
        width = self.dimen.w - 2 * Size.padding.fullscreen,
        height = height - 2 * Size.padding.default,
        dialog = self,
        html_link_tapped_callback = function(link) self.on_link(link.uri) end,
    }
    self.text.scroll_callback = function() self:number() end
    self:number(true)
    self[1] = FrameContainer:new{
        width = self.dimen.w,
        height = self.dimen.h,
        background = Blitbuffer.COLOR_WHITE,
        bordersize = 0,
        margin = 0,
        padding = 0,
        VerticalGroup:new{
            align = "left",
            self.title_bar,
            CenterContainer:new{ dimen = Geom:new{ w = self.dimen.w, h = height }, self.text },
        },
    }
    if self.ratio > 0 then self.text:scrollToRatio(self.ratio) end
    if Device:isTouchDevice() then
        self.ges_events.Swipe = { GestureRange:new{ ges = "swipe", range = self.dimen } }
    end
    if Device:hasKeys() then
        self.key_events.Close = { { Device.input.group.Back } }
    end
end

-- Shows which page this is.
function Viewer:number(quietly)
    local pages = self.text.htmlbox_widget
    local shown = ("%d of %d"):format(pages.page_number, pages.page_count)
    if self.note then shown = shown .. " · " .. self.note end
    self.title_bar:setSubTitle(shown, quietly)
end

-- Up and down are taken by the text itself.
function Viewer:onSwipe(_, gesture)
    local direction = BD.flipDirectionIfMirroredUILayout(gesture.direction)
    if direction == "west" then
        self.text:scrollText(1)
    elseif direction == "east" then
        self.text:scrollText(-1)
    end
    return true
end

function Viewer:onShow()
    UIManager:setDirty(self, function() return "flashui", self.dimen end)
    return true
end

function Viewer:onClose()
    UIManager:close(self)
    return true
end

function Viewer:onCloseWidget()
    UIManager:setDirty(nil, function() return "flashui", self.dimen end)
end

return Viewer
