package dev.devicebridge.devicebridge

import android.content.Context

/** The agent and its network adapters outlive the activity while tmux is active. */
internal class AndroidAgent private constructor(context: Context) {
    companion object {
        private var instance: AndroidAgent? = null
        var screenChanged: ((Map<String, Any?>) -> Unit)? = null
        @Volatile var directEnvironment: (() -> Map<String, String>)? = null

        fun get(context: Context): AndroidAgent =
            instance ?: AndroidAgent(context.applicationContext).also { instance = it }
    }

    private val documents = DocumentsGateway(context)
    private val tailnet = AndroidTailnet.coordinator(context)
    val wireguard = WireguardCoordinator(context)
    val lan = LanCoordinator(
        context,
        {
            documents.environment() + directEnvironment?.invoke().orEmpty() + mapOf(
                "DEVICEBRIDGE_SYNCTHING_BINARY" to GoBinaryManager.resolve(context, "sync").absolutePath,
                "TMPDIR" to context.cacheDir.absolutePath,
            )
        },
        { tailnet.enabled() || wireguard.enabled() },
        ::networkChanged,
    )

    private fun directNetwork(network: Map<String, Any?>): Boolean {
        val iface = network["interface"] as? String ?: ""
        return network["kind"] in setOf("hotspot", "wifi_direct") ||
            iface.startsWith("ap") || iface.startsWith("swlan") || iface.startsWith("p2p")
    }

    private fun networkChanged(value: Map<String, Any?>) {
        @Suppress("UNCHECKED_CAST")
        val network = value["network"] as? Map<String, Any?>
        val direct = network?.let(::directNetwork) == true
        val overlay = if (direct) lan.networks().firstOrNull { it["kind"] == "wifi" } ?: network else network
        val extraDirect = if (direct) network else lan.networks().firstOrNull(::directNetwork)
        val receiver = if (value["state"] == "disabled") "" else "127.0.0.1:8731"
        tailnet.network(overlay, receiver, extraDirect)
        wireguard.network(overlay, receiver)
        screenChanged?.invoke(value)
    }

    fun terminalActive(value: Boolean) {
        lan.terminalActive(value)
        tailnet.terminalActive(value)
        wireguard.terminalActive(value)
    }
}
