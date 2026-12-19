// Tests classification of same-UID Termux workspace processes vs Covey services and agent chats.
package com.afzaltahir.covey

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class WorkspaceProcessesTest {
    private val roots = listOf(
        "/data/data/com.termux/files/usr",
        "/data/data/com.termux/files/home",
        "/data/user/0/com.termux/files/usr",
        "/data/user/0/com.termux/files/home",
    )

    @Test
    fun countsDetachedTermuxUserDaemons() {
        assertTrue(
            ResourceUsage.isWorkspaceProcess(
                name = "panel",
                exe = "/data/data/com.termux/files/home/rok-local/bin/panel",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "panel serve",
                envHasChatId = false,
                state = 'S',
                termuxRoots = roots,
            )
        )
        assertTrue(
            ResourceUsage.isWorkspaceProcess(
                name = "kingdomd",
                exe = "/data/data/com.termux/files/home/rok-local/releases/r1/bin/kingdomd",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "kingdomd",
                envHasChatId = false,
                state = 'S',
                termuxRoots = roots,
            )
        )
    }

    @Test
    fun excludesCoveyServicesAdbServerZombiesAndChatProcesses() {
        assertFalse(
            ResourceUsage.isWorkspaceProcess(
                name = "libcovey_core.s",
                exe = "/data/app/com.termux/lib/arm64/libcovey_core.so",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "libcovey_core.so agent",
                envHasChatId = false,
                state = 'S',
                termuxRoots = roots,
            )
        )
        assertFalse(
            ResourceUsage.isWorkspaceProcess(
                name = "adb",
                exe = "/data/data/com.termux/files/usr/bin/adb",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "adb -L tcp:5037 fork-server server",
                envHasChatId = false,
                state = 'S',
                termuxRoots = roots,
            )
        )
        assertFalse(
            ResourceUsage.isWorkspaceProcess(
                name = "sshd",
                exe = "/data/data/com.termux/files/usr/bin/sshd",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "sshd -D",
                envHasChatId = false,
                state = 'S',
                termuxRoots = roots,
            )
        )
        assertFalse(
            ResourceUsage.isWorkspaceProcess(
                name = "node",
                exe = "/data/data/com.termux/files/usr/bin/node",
                cwd = "/data/data/com.termux/files/home/proj",
                cmdline = "node server.js",
                envHasChatId = true,
                state = 'S',
                termuxRoots = roots,
            )
        )
        assertFalse(
            ResourceUsage.isWorkspaceProcess(
                name = "panel",
                exe = "/data/data/com.termux/files/home/rok-local/bin/panel",
                cwd = "/data/data/com.termux/files/home",
                cmdline = "panel serve",
                envHasChatId = false,
                state = 'Z',
                termuxRoots = roots,
            )
        )
    }
}
