package main

import "github.com/go-gui-org/go-gui/gui"

// The colours of web/static/app.css, and a red: the web has no colour for errors.
var (
	darkTheme = theme(gui.ThemeDark.Cfg,
		0x16171f, 0x1e202b, 0xc8d0ec, 0x8b93b8, 0x363b54, 0x7aa2f7, 0x101119, 0xe0af68, 0xf7768e)
	lightTheme = theme(gui.ThemeLight.Cfg,
		0xeceae3, 0xf8f7f2, 0x25262e, 0x5a5d6e, 0xb9b6aa, 0x2e56b8, 0xffffff, 0x8a5300, 0xa8202a)
)

func theme(c gui.ThemeCfg, bg, panel, fg, dim, line, accent, onAccent, warn, bad int) gui.Theme {
	c.TextStyleDef.Family, c.TextStyleDef.Size, c.TextStyleDef.Color = "Menlo", 13, gui.Hex(fg)
	c.MonoFontFamily = "Menlo"
	// Zero takes every text size from TextStyleDef.
	c.SizeTextTiny, c.SizeTextXSmall, c.SizeTextSmall = 0, 0, 0
	c.SizeTextMedium, c.SizeTextLarge, c.SizeTextXLarge = 0, 0, 0
	c.Radius, c.RadiusSmall, c.RadiusMedium, c.RadiusLarge = 2, 2, 2, 2
	c.SizeBorder, c.FocusRing = 1, nil

	c.ColorBackground, c.ColorPanel, c.ColorInterior = gui.Hex(bg), gui.Hex(panel), gui.Hex(panel)
	c.ColorHover, c.ColorFocus, c.ColorActive = gui.Hex(line), gui.Hex(line), gui.Hex(line)
	c.ColorBorder, c.ColorSeparator, c.ColorBorderFocus = gui.Hex(line), gui.Hex(line), gui.Hex(accent)
	c.ColorTextSecondary, c.ColorTextLabel = gui.Hex(dim), gui.Hex(dim)
	c.ColorTextDisabled, c.ColorTextPlaceholder = gui.Hex(dim), gui.Hex(dim)
	c.ColorSelect, c.ColorTextOnSelect = gui.Hex(accent), gui.Hex(onAccent)
	c.ColorAccent, c.ColorAccentHover, c.ColorAccentPressed = gui.Hex(accent), gui.Hex(accent), gui.Hex(accent)
	c.ColorTextOnAccent, c.ColorAccentSubtle = gui.Hex(onAccent), gui.Hex(line)
	c.ColorSuccess, c.ColorWarning, c.ColorError = gui.Hex(accent), gui.Hex(warn), gui.Hex(bad)
	c.ColorSuccessSubtle, c.ColorWarningSubtle, c.ColorErrorSubtle = gui.Hex(panel), gui.Hex(panel), gui.Hex(panel)
	return gui.ThemeMaker(c)
}
