//go:build !slim || agents || mcp

// The Covey MCP browser tool: one `browser` tool with an action argument in place of the nineteen browser_* tools, which stay callable (unlisted) for one release.
package main

import (
	"context"
	"errors"
	"sort"
	"strings"
)

// browserActions maps each browser action to the handler of its former browser_* tool.
var browserActions = map[string]func(ctx context.Context, e *mcpEnv, a map[string]any) (any, error){
	"open": toolBrowserOpen, "snapshot": toolBrowserSnapshot, "click": toolBrowserClick, "type": toolBrowserType,
	"key": toolBrowserKey, "eval": toolBrowserEval, "screenshot": toolBrowserScreenshot, "console": toolBrowserConsole,
	"back": toolBrowserBack, "wait": toolBrowserWait, "tabs": toolBrowserTabs, "tab_new": toolBrowserTabNew,
	"tab_select": toolBrowserTabSelect, "tab_close": toolBrowserTabClose, "layout": toolBrowserLayout,
	"resize": toolBrowserResize, "profiles": toolBrowserProfiles, "cookies_sync": toolBrowserCookiesSync, "close": toolBrowserClose,
}

func browserTool() mcpTool {
	actions := make([]string, 0, len(browserActions))
	for k := range browserActions {
		actions = append(actions, k)
	}
	sort.Strings(actions)
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	typed := func(t, d string) map[string]any { return map[string]any{"type": t, "description": d} }
	t := mcpTool{Name: "browser",
		Description: "Drive a device's browser: Covey's own on Android (the owner allows it once: ⋮ → Agent control), or a Chromium-family one Covey starts on a laptop. " +
			"open url (a localhost address of this device is exposed there first) and snapshot return the text and numbered refs; click, type, key and wait act on them; eval, screenshot, console and back do as named. " +
			"Also tabs, tab_new, tab_select, tab_close, layout, resize, profiles, cookies_sync and close: their arguments are in mcp action=tools server=covey tool=browser.",
		Schema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{
			"action":       map[string]any{"type": "string", "enum": actions},
			"device":       str(deviceArg),
			"tab":          str("Tab id from action=tabs (default: the active tab)."),
			"url":          str("open, tab_new: the URL (http, https, file, about:)."),
			"ref":          typed("integer", "click, type: the element's ref from the snapshot."),
			"selector":     str("click, type, wait: a CSS selector."),
			"text":         str("click, type: the element's visible text or label; wait: text to wait for."),
			"value":        str("type: what to type."),
			"clear":        typed("boolean", "type: replace the field's value (default true); console: clear after reading."),
			"submit":       typed("boolean", "type: press Enter afterwards."),
			"key":          str("key: Enter, Tab, Escape, Backspace, ArrowDown…"),
			"expression":   str("eval: JavaScript; its JSON value is returned (promises awaited)."),
			"full":         typed("boolean", "screenshot: the whole page."),
			"lines":        typed("integer", "console: how many (default 50)."),
			"timeout":      typed("integer", "wait: seconds (default 15, max 50)."),
			"max_text":     typed("integer", "snapshot: page text characters (default 12000)."),
			"max_elements": typed("integer", "snapshot: elements listed (default 150)."),
			"visible":      typed("boolean", "open on a laptop: show a window instead of headless."),
			"accounts":     typed("boolean", "open on a laptop: use the owner's signed-in browser profile (another device needs its Signed-in browser grant)."),
			"browser":      str("open with accounts: chromium, chrome, edge, brave or firefox (default: the most recently used)."),
			"profile":      str("open with accounts: a profile from action=profiles."),
			"expose":       typed("boolean", "open: expose a localhost URL's port on that device (default true)."),
			"new_tab":      typed("boolean", "open: in a new tab."),
			"background":   typed("boolean", "open with new_tab, tab_new: keep the current tab shown."),
			"mode":         map[string]any{"type": "string", "enum": []string{"single", "columns", "rows"}, "description": "layout: one tab, side by side or stacked."},
			"tabs":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "layout: the two tabs to split."},
			"ratio":        typed("number", "layout: share of the first tab, 0.2–0.8."),
			"pane":         map[string]any{"type": "string", "enum": []string{"normal", "maximized"}, "description": "layout: the browser pane's size."},
			"width":        typed("integer", "resize: CSS px (0 restores)."),
			"height":       typed("integer", "resize: CSS px."),
			"scale":        typed("number", "resize: device pixel ratio (default 1)."),
			"mobile":       typed("boolean", "resize: emulate a phone."),
			"stop":         typed("boolean", "close: also quit Covey's browser on this device."),
		}},
		run: toolBrowser}
	t.full = t.Schema
	usual := map[string]any{}
	for name, p := range t.full["properties"].(map[string]any) {
		if usualBrowserArgs[name] {
			usual[name] = p
		}
	}
	t.Schema = map[string]any{"type": "object", "required": []string{"action"}, "properties": usual}
	return t
}

// usualBrowserArgs are the arguments every agent sees; the rest are for rare actions.
var usualBrowserArgs = map[string]bool{"action": true, "device": true, "tab": true, "url": true, "ref": true, "selector": true, "text": true,
	"value": true, "submit": true, "key": true, "expression": true, "timeout": true, "accounts": true}

func toolBrowser(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	action := strings.ToLower(strings.TrimSpace(argString(a, "action")))
	run := browserActions[strings.TrimPrefix(action, "browser_")]
	if run == nil {
		return nil, errors.New("unknown browser action " + action)
	}
	return run(ctx, e, a)
}

// legacyBrowserTools are the former browser_* tools, callable but no longer listed.
func legacyBrowserTools() []mcpTool {
	tools := []mcpTool{
		{Name: "browser_open", Description: "Open a URL in a device's browser: Covey's built-in browser on Android (the owner turns on ⋮ → Agent control in a browser pane once), or on a laptop a Chromium/Chrome/Edge/Brave Covey starts (headless unless visible). A localhost URL of this device opened on another device is exposed there first (port_expose), so a dev server here can be tested on the phone. Returns the page snapshot.",
			Schema: schema(map[string]string{"url": "The URL (http, https, file, about:).", "device": "string: " + deviceArg, "visible": "boolean: On a laptop, show a browser window instead of headless (when a display is available).", "accounts": "boolean: On a laptop, use the owner's signed-in browser profile (its cookies and sessions) instead of Covey's clean one, so pages that need a login work there. On another device this needs its Signed-in browser grant.", "browser": "string: With accounts: chromium, chrome, edge, brave or firefox (default: the most recently used; see browser_profiles).", "profile": "string: With accounts: the profile directory or name from browser_profiles.", "expose": "boolean: Expose a localhost URL's port on that device (default true).", "tab": tabArg, "new_tab": "boolean: Open it in a new tab.", "background": "boolean: With new_tab, keep the current tab shown."}, "url"), run: toolBrowserOpen},
		{Name: "browser_snapshot", Description: "The current page as text: URL, title, visible text and the numbered interactive elements (ref) to click or type into.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "max_text": "integer: Characters of page text (default 12000).", "max_elements": "integer: Elements listed (default 150)."}), run: toolBrowserSnapshot},
		{Name: "browser_click", Description: "Click an element by snapshot ref, CSS selector or visible text, then return the new snapshot.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "ref": "integer: The element's ref from browser_snapshot.", "selector": "A CSS selector.", "text": "The element's visible text."}), run: toolBrowserClick},
		{Name: "browser_type", Description: "Type into a field (by ref, selector or text), optionally clearing it first and pressing Enter.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "ref": "integer: The field's ref.", "selector": "A CSS selector.", "text": "The field's label or visible text.", "value": "What to type.", "clear": "boolean: Replace the field's value (default true).", "submit": "boolean: Press Enter afterwards."}, "value"), run: toolBrowserType},
		{Name: "browser_key", Description: "Press a key on the page (Enter, Tab, Escape, Backspace, ArrowDown, …).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "key": "The key name."}, "key"), run: toolBrowserKey},
		{Name: "browser_eval", Description: "Evaluate JavaScript in the page and return its JSON value (promises are awaited).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "expression": "The JavaScript expression."}, "expression"), run: toolBrowserEval},
		{Name: "browser_screenshot", Description: "A PNG of the page (the viewport, or the full page).",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "full": "boolean: The whole page, not just the viewport."}), run: toolBrowserScreenshot},
		{Name: "browser_console", Description: "The page's recent console messages and uncaught exceptions since Covey attached.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "lines": "integer: How many (default 50).", "clear": "boolean: Clear them after reading."}), run: toolBrowserConsole},
		{Name: "browser_back", Description: "Go back in the page's history and return the snapshot.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg}), run: toolBrowserBack},
		{Name: "browser_wait", Description: "Wait until the page shows some text or an element matching a selector.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "text": "Text to wait for.", "selector": "CSS selector to wait for.", "timeout": "integer: Seconds (default 15, max 50)."}), run: toolBrowserWait},
		{Name: "browser_tabs", Description: "The browser's tabs (id, URL, title, which is active and shown) and, in Covey's built-in browser, its layout (single, side by side, stacked) and pane size.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg}), run: toolBrowserTabs},
		{Name: "browser_tab_new", Description: "Open a new tab (with a URL, or blank) and make it active unless background. Other browser_* tools act on the active tab or the one named by `tab`.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "url": "The URL (optional).", "background": "boolean: Keep the current tab shown."}), run: toolBrowserTabNew},
		{Name: "browser_tab_select", Description: "Make a tab the active (shown) one.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": "The tab id from browser_tabs."}, "tab"), run: toolBrowserTabSelect},
		{Name: "browser_tab_close", Description: "Close a tab.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": "The tab id from browser_tabs."}, "tab"), run: toolBrowserTabClose},
		{Name: "browser_layout", Description: "Covey's built-in browser (Android): show one tab, or two side by side (columns) or stacked (rows) with a split ratio, and make the browser pane fill the terminal (maximized) or return to normal. Use it to compare pages or watch two tabs at once.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"device": map[string]any{"type": "string", "description": deviceArg},
				"mode":   map[string]any{"type": "string", "enum": []string{"single", "columns", "rows"}, "description": "single, columns (side by side) or rows (stacked)."},
				"tabs":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The two tabs to split (default: the active one and the most recent other)."},
				"ratio":  map[string]any{"type": "number", "description": "Share of the first tab, 0.2–0.8 (default 0.5)."},
				"pane":   map[string]any{"type": "string", "enum": []string{"normal", "maximized"}, "description": "The browser pane's size in the terminal."},
			}}, run: toolBrowserLayout},
		{Name: "browser_resize", Description: "Set a tab's viewport in CSS pixels (for example 390x844 with mobile=true to test a phone layout on a laptop, or 1280x800 for desktop on a phone); width 0 restores the browser's own size.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "tab": tabArg, "width": "integer: CSS px (0 resets).", "height": "integer: CSS px.", "scale": "number: Device pixel ratio (default 1).", "mobile": "boolean: Emulate a phone (touch, mobile viewport)."}), run: toolBrowserResize},
		{Name: "browser_profiles", Description: "The signed-in browser profiles on a laptop (Chromium, Chrome, Edge, Brave, Firefox) that browser_open with accounts can use. Chromium-family profiles are copied (logins made in the copy stay in Covey); Firefox's cookies are loaded into Covey's Chromium and refreshed ones are written back to Firefox when it is closed. Site data other than cookies (localStorage, IndexedDB) does not come from Firefox.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg}), run: toolBrowserProfiles},
		{Name: "browser_cookies_sync", Description: "Write cookies the Firefox-backed session refreshed (new tokens, new sign-ins) back to that Firefox profile now. Firefox must be closed; otherwise they wait. browser_close and the end of this MCP session do it too.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg}), run: toolBrowserCookiesSync},
		{Name: "browser_close", Description: "Let go of a device's browser; on this device, stop also quits the browser Covey started.",
			Schema: schema(map[string]string{"device": "string: " + deviceArg, "stop": "boolean: Quit Covey's browser on this device."}), run: toolBrowserClose},
	}
	for i := range tools {
		tools[i].hidden = true
	}
	return tools
}
