// Tests the termux-open receiver's path rules: shareable roots without prefix tricks, and '#' kept in file names.
package com.termux.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class TermuxOpenReceiverTest {
    private val roots = listOf(File("/data/data/com.termux/files"), File("/storage/emulated/0"), File("/data/data/com.termux/cache/updates"))

    @Test
    fun filesUnderTheRootsAreShareable() {
        assertTrue(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/files/home/notes.txt"), roots))
        assertTrue(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/files/usr/share/doc/a.html"), roots))
        assertTrue(TermuxOpenReceiver.isUnder(File("/storage/emulated/0/Download/app.apk"), roots))
        assertTrue(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/cache/updates/covey-1.apk"), roots))
    }

    @Test
    fun rootsThemselvesAndLookalikesAreRefused() {
        assertFalse(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/files"), roots))
        assertFalse(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/files2/x"), roots))
        assertFalse(TermuxOpenReceiver.isUnder(File("/data/data/com.termux/cache/other.apk"), roots))
        assertFalse(TermuxOpenReceiver.isUnder(File("/data/data/com.other/files/x"), roots))
        assertFalse(TermuxOpenReceiver.isUnder(File("/storage/emulated/01/x"), roots))
    }

    @Test
    fun fragmentStaysPartOfTheFileName() {
        assertEquals("/data/data/com.termux/files/home/a#b.txt", TermuxOpenReceiver.joinFragment("/data/data/com.termux/files/home/a", "b.txt"))
        assertEquals("/x/y.txt", TermuxOpenReceiver.joinFragment("/x/y.txt", null))
        assertEquals("/x/y.txt", TermuxOpenReceiver.joinFragment("/x/y.txt", ""))
        assertNull(TermuxOpenReceiver.joinFragment(null, "b"))
    }
}
