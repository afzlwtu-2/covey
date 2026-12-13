// Unit tests for the browser's tab model (ids, activation, closing, split layouts) and the CDP bridge's own `/covey/` HTTP routing.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class BrowserTabsTest {
    private fun refused(code: String, block: () -> Unit) {
        try {
            block()
            fail("expected $code")
        } catch (e: BrowserError) {
            assertEquals(code, e.code)
        }
    }

    @Test
    fun firstTabIsT1AndBackgroundTabsStayBehind() {
        val tabs = BrowserTabs()
        assertEquals("t1", tabs.add(background = true))
        assertEquals("t1", tabs.active)
        assertEquals("t2", tabs.add(background = true))
        assertEquals("t1", tabs.active)
        assertEquals("t3", tabs.add(background = false))
        assertEquals("t3", tabs.active)
        assertEquals(listOf("t3"), tabs.slots())
    }

    @Test
    fun splitDefaultsToActiveAndMostRecentOther() {
        val tabs = BrowserTabs()
        tabs.add(false) // t1
        tabs.add(false) // t2
        tabs.add(false) // t3
        tabs.activate("t1")
        tabs.setLayout("columns", null, null)
        assertEquals(listOf("t1", "t3"), tabs.slots())
        assertEquals("t1", tabs.active)
        // Activating a tab outside the split puts it in the active tab's slot.
        tabs.activate("t2")
        assertEquals(listOf("t2", "t3"), tabs.slots())
        // Activating the other side only moves focus.
        tabs.activate("t3")
        assertEquals(listOf("t2", "t3"), tabs.slots())
        tabs.setLayout("rows", null, 0.95)
        assertEquals("rows", tabs.mode)
        assertEquals(listOf("t2", "t3"), tabs.slots())
        assertEquals(BrowserTabs.MAX_RATIO, tabs.ratio, 0.0)
        tabs.setLayout("single", null, null)
        assertEquals(listOf("t3"), tabs.slots())
    }

    @Test
    fun explicitSplitTabsAndValidation() {
        val tabs = BrowserTabs()
        tabs.add(false)
        tabs.add(false)
        tabs.add(false)
        tabs.setLayout("columns", listOf("t1", "t2"), 0.3)
        assertEquals(listOf("t1", "t2"), tabs.slots())
        assertEquals("t1", tabs.active, "the active tab moves into the split")
        assertEquals(0.3, tabs.ratio, 0.0)
        refused("bad_mode") { tabs.setLayout("grid", null, null) }
        refused("unknown_tab") { tabs.setLayout("rows", listOf("t1", "t9"), null) }
        refused("bad_tabs") { tabs.setLayout("rows", listOf("t1", "t1"), null) }
        refused("bad_tabs") { tabs.setLayout("rows", listOf("t1"), null) }
        refused("bad_tabs") { tabs.setLayout("single", listOf("t1", "t2"), null) }
        refused("bad_ratio") { tabs.setLayout(null, null, Double.NaN) }
        // A refused request changes nothing.
        assertEquals("columns", tabs.mode)
        assertEquals(listOf("t1", "t2"), tabs.slots())
        tabs.setLayout("single", listOf("t2"), null)
        assertEquals(listOf("t2"), tabs.slots())
    }

    @Test
    fun splitNeedsTwoTabs() {
        val tabs = BrowserTabs()
        refused("no_tabs") { tabs.setLayout("columns", null, null) }
        tabs.add(false)
        refused("one_tab") { tabs.setLayout("columns", null, null) }
    }

    private fun assertEquals(expected: Any?, actual: Any?, message: String) = org.junit.Assert.assertEquals(message, expected, actual)

    @Test
    fun closingTabsRefillsTheSplitOrLeavesIt() {
        val tabs = BrowserTabs()
        tabs.add(false) // t1
        tabs.add(false) // t2
        tabs.add(false) // t3
        tabs.setLayout("columns", listOf("t2", "t3"), null)
        tabs.activate("t3")
        assertTrue(tabs.close("t3"))
        assertEquals("t2", tabs.active)
        assertEquals(listOf("t2", "t1"), tabs.slots())
        assertTrue(tabs.close("t1"))
        assertEquals("single", tabs.mode)
        assertEquals(listOf("t2"), tabs.slots())
        assertFalse(tabs.close("t1"))
        assertTrue(tabs.close("t2"))
        assertNull(tabs.active)
        assertTrue(tabs.slots().isEmpty())
        // Ids are not reused while the browser runs, and start again once it closes.
        assertEquals("t4", tabs.add(false))
        tabs.clear()
        assertEquals("t1", tabs.add(false))
    }

    @Test
    fun closingTheActiveSingleTabActivatesTheMostRecent() {
        val tabs = BrowserTabs()
        tabs.add(false)
        tabs.add(false)
        tabs.add(false)
        tabs.activate("t1")
        tabs.activate("t3")
        tabs.close("t3")
        assertEquals("t1", tabs.active)
    }
}

class BrowserHttpTest {
    @Test
    fun findsTheEndOfTheHead() {
        val raw = "GET /covey/tabs HTTP/1.1\r\nHost: 127.0.0.1:9222\r\n\r\n{\"a\":1}".toByteArray()
        val end = BrowserHttp.headEnd(raw, raw.size)
        assertEquals("{\"a\":1}", String(raw, end, raw.size - end))
        assertEquals(-1, BrowserHttp.headEnd(raw, 20))
    }

    @Test
    fun parsesTheRequestLineAndHeaders() {
        val head = BrowserHttp.parseHead("POST /covey/layout HTTP/1.1\r\nContent-Length: 17\r\nHost: x")!!
        assertEquals("POST", head.method)
        assertEquals("/covey/layout", head.path)
        assertEquals(17, head.contentLength)
        assertNull(BrowserHttp.parseHead("hello"))
        assertNull(BrowserHttp.parseHead("GET /json/list"))
    }

    @Test
    fun coveyPathsAreAnsweredAndTheRestPassesThrough() {
        assertTrue(BrowserHttp.isCovey("/covey/tabs"))
        assertFalse(BrowserHttp.isCovey("/json/list"))
        assertFalse(BrowserHttp.isCovey("/devtools/page/ABC"))
        assertFalse(BrowserHttp.isCovey("/coveyx"))
    }

    @Test
    fun routesTheEndpoints() {
        assertEquals(BrowserHttp.Route("list"), BrowserHttp.route("GET", "/covey/tabs"))
        assertEquals(BrowserHttp.Route("list"), BrowserHttp.route("GET", "/covey/tabs/?x=1"))
        assertEquals(BrowserHttp.Route("open"), BrowserHttp.route("POST", "/covey/tabs"))
        assertEquals(BrowserHttp.Route("activate", "t2"), BrowserHttp.route("POST", "/covey/tabs/t2/activate"))
        assertEquals(BrowserHttp.Route("close", "t2"), BrowserHttp.route("POST", "/covey/tabs/t2/close"))
        assertEquals(BrowserHttp.Route("layout"), BrowserHttp.route("POST", "/covey/layout"))
        assertEquals(BrowserHttp.Route("method"), BrowserHttp.route("GET", "/covey/tabs/t2/close"))
        assertEquals(BrowserHttp.Route("method"), BrowserHttp.route("DELETE", "/covey/tabs"))
        assertEquals(BrowserHttp.Route("not_found"), BrowserHttp.route("GET", "/covey/nothing"))
    }

    @Test
    fun writesJsonAndResponses() {
        val text = BrowserHttp.json(mapOf(
            "tabs" to listOf(mapOf("id" to "t1", "title" to "a \"b\"\n", "active" to true)),
            "ratio" to 0.5,
            "none" to null,
        ))
        assertEquals("""{"tabs":[{"id":"t1","title":"a \"b\"\n","active":true}],"ratio":0.5,"none":null}""", text)
        val response = String(BrowserHttp.response(404, "{}"))
        assertTrue(response.startsWith("HTTP/1.1 404 Not Found\r\n"))
        assertTrue(response.contains("Content-Type: application/json\r\n"))
        assertTrue(response.contains("Content-Length: 2\r\n"))
        assertTrue(response.contains("Connection: close\r\n"))
        assertTrue(response.endsWith("\r\n\r\n{}"))
    }
}
