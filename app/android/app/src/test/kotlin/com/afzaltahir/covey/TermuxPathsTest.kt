// Tests that the built-in Termux uses Termux's own folders with the /data/data spelling.
package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Test
import java.io.File

class TermuxPathsTest {
    @Test
    fun primaryUserUsesTermuxSpelling() {
        val files = File("/data/user/0/com.termux/files")
        assertEquals("/data/data/com.termux", TermuxPaths.dataDir(files).path)
        assertEquals("/data/data/com.termux/files/usr", TermuxPaths.prefix(files).path)
        assertEquals("/data/data/com.termux/files/home", TermuxPaths.home(files).path)
    }

    @Test
    fun otherUsersKeepTheirFolder() {
        val files = File("/data/user/10/com.termux/files")
        assertEquals("/data/user/10/com.termux/files/usr", TermuxPaths.prefix(files).path)
        assertEquals("/data/data/com.termux/files/home", TermuxPaths.home(File("/data/data/com.termux/files")).path)
    }
}
