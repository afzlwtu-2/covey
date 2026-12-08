package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class CdpBridgeTest {
    private val table = listOf(
        "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
        // The bridge's listener and its accepted side (this app).
        "   0: 0100007F:2406 00000000:0000 0A 00000000:00000000 00:00000000 00000000 10147        0 1 1",
        "   1: 0100007F:2406 0100007F:A1B2 01 00000000:00000000 00:00000000 00000000 10147        0 2 1",
        // Client sockets: Termux (same app UID) and another app.
        "   2: 0100007F:A1B2 0100007F:2406 01 00000000:00000000 00:00000000 00000000 10147        0 3 1",
        "   3: 0100007F:C3D4 0100007F:2406 01 00000000:00000000 00:00000000 00000000 10233        0 4 1",
    )

    @Test
    fun findsTheClientSideOwner() {
        assertEquals(10147, CdpBridge.ownerUidIn(table, 0xA1B2, 9222))
        assertEquals(10233, CdpBridge.ownerUidIn(table, 0xC3D4, 9222))
    }

    @Test
    fun unknownConnectionHasNoOwner() {
        assertNull(CdpBridge.ownerUidIn(table, 0x1234, 9222))
        assertNull(CdpBridge.ownerUidIn(emptyList(), 0xA1B2, 9222))
    }
}
