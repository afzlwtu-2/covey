package com.afzaltahir.covey

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ShellUserServerTest {
    @Test
    fun quotesEveryArgument() {
        assertEquals(
            "cd '/sdcard/My Files' 2>/dev/null || cd /data/local/tmp; exec 'pm' 'list' 'packages' 'it'\\''s'",
            ShellUserServer.buildScript(listOf("pm", "list", "packages", "it's"), "/sdcard/My Files"),
        )
    }

    @Test
    fun noArgumentsStartsAShell() {
        assertEquals("cd /data/local/tmp; exec /system/bin/sh -i", ShellUserServer.buildScript(emptyList(), ""))
    }

    @Test
    fun refusalsSayWhatToChange() {
        assertTrue(ShellUserServer.refusal(false, false, false, false).contains("start Shizuku"))
        assertTrue(ShellUserServer.refusal(false, false, false, false).contains("Local ADB"))
        assertTrue(ShellUserServer.refusal(true, false, false, false).contains("allow Covey in Shizuku"))
        assertTrue(ShellUserServer.refusal(true, true, true, false).contains("Shizuku features"))
    }
}
