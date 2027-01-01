import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/screen_cache.dart';

/// Built-in architecture, permissions, battery/efficiency, and runtime binary guide.
class WikiScreen extends StatefulWidget {
  const WikiScreen({super.key, required this.core, this.initialTopic = 'all'});

  final CoreBridge core;
  final String initialTopic;

  @override
  State<WikiScreen> createState() => _WikiScreenState();
}

class _WikiScreenState extends State<WikiScreen> {
  late String topic = widget.initialTopic;
  String query = '';
  Map<String, dynamic> settings = {};
  Map<String, dynamic> caps = {};
  Map<String, dynamic> goStatus = {};

  static const _topics = <(String id, String label)>[
    ('all', 'All'),
    ('modes', 'Privilege Modes'),
    ('connections', 'Connections & Battery'),
    ('files', 'File Access'),
    ('binaries', 'Binaries & Termux'),
  ];

  @override
  void initState() {
    super.initState();
    if (ScreenCache.read<List>(widget.core, 'wiki') case final cached?) {
      settings = cached[0] as Map<String, dynamic>;
      caps = cached[1] as Map<String, dynamic>;
      goStatus = cached[2] as Map<String, dynamic>;
    }
    _load();
  }

  Future<void> _load() async {
    try {
      final s = await widget.core.appSettings();
      Map<String, dynamic> c = {};
      try {
        c = await widget.core.platformCapabilities();
      } catch (_) {}
      Map<String, dynamic> g = {};
      if (s['go_runtime'] is Map) {
        g = Map<String, dynamic>.from(s['go_runtime'] as Map);
      } else {
        try {
          g = await widget.core.goBinariesStatus();
        } catch (_) {}
      }
      ScreenCache.write(widget.core, 'wiki', [s, c, g]);
      if (mounted) {
        setState(() {
          settings = s;
          caps = c;
          goStatus = g;
        });
      }
    } catch (_) {
      // The guide stays readable with the last known device details.
    }
  }

  bool _showSection(String sectionId, String searchableText) {
    if (topic != 'all' && topic != sectionId) {
      return false;
    }
    final q = query.trim().toLowerCase();
    if (q.isEmpty) {
      return true;
    }
    return searchableText.toLowerCase().contains(q);
  }

  Widget _badge(BuildContext context, String label, {bool highlight = false}) {
    final cs = Theme.of(context).colorScheme;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      decoration: BoxDecoration(
        color: highlight ? cs.primaryContainer : cs.surfaceContainerHighest,
        borderRadius: BorderRadius.circular(20),
        border: Border.all(
          color: highlight
              ? cs.primary.withValues(alpha: 0.45)
              : cs.outlineVariant.withValues(alpha: 0.6),
        ),
      ),
      child: Text(
        label,
        style: Theme.of(context).textTheme.labelSmall?.copyWith(
          color: highlight ? cs.onPrimaryContainer : cs.onSurfaceVariant,
          fontWeight: FontWeight.w700,
        ),
      ),
    );
  }

  Widget _sectionHeader(
    BuildContext context,
    IconData icon,
    String title,
    String subtitle,
  ) {
    final cs = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.only(top: 12, bottom: 10),
      child: Row(
        children: [
          Container(
            padding: const EdgeInsets.all(10),
            decoration: BoxDecoration(
              color: cs.primaryContainer,
              borderRadius: BorderRadius.circular(14),
            ),
            child: Icon(icon, color: cs.onPrimaryContainer, size: 20),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  style: Theme.of(context).textTheme.titleMedium
                      ?.copyWith(fontWeight: FontWeight.w700),
                ),
                Text(
                  subtitle,
                  style: Theme.of(context).textTheme.bodySmall
                      ?.copyWith(color: cs.onSurfaceVariant),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _infoCard(
    BuildContext context, {
    required String title,
    required List<(String label, bool highlight)> badges,
    required String summary,
    required List<(String heading, String detail)> rows,
  }) {
    final cs = Theme.of(context).colorScheme;
    return Card(
      margin: const EdgeInsets.only(bottom: 12),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              title,
              style: Theme.of(context).textTheme.titleSmall
                  ?.copyWith(fontWeight: FontWeight.w700),
            ),
            if (badges.isNotEmpty) ...[
              const SizedBox(height: 8),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final b in badges)
                    _badge(context, b.$1, highlight: b.$2),
                ],
              ),
            ],
            const SizedBox(height: 10),
            Text(summary),
            const SizedBox(height: 10),
            for (final r in rows)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: RichText(
                  text: TextSpan(
                    style: Theme.of(context).textTheme.bodySmall
                        ?.copyWith(color: cs.onSurface, height: 1.38),
                    children: [
                      TextSpan(
                        text: '${r.$1}: ',
                        style: const TextStyle(fontWeight: FontWeight.w700),
                      ),
                      TextSpan(text: r.$2),
                    ],
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final android = settings['android'] == true;
    final execMode = '${settings['execution_mode'] ?? 'standard'}';
    final goVer = '${goStatus['version'] ?? '1.4.0'}';
    final modeText = switch (execMode) {
      'root' => 'Root (UID 0 verified)',
      'shizuku' => 'Shizuku (ADB shell)',
      _ => android ? 'Standard (no Root / Shizuku)' : 'Linux desktop',
    };

    return Scaffold(
      appBar: AppBar(title: const Text('Covey Wiki')),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 820),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(20, 12, 20, 32),
              children: [
                Container(
                  padding: const EdgeInsets.all(20),
                  margin: const EdgeInsets.only(bottom: 16),
                  decoration: BoxDecoration(
                    borderRadius: BorderRadius.circular(22),
                    gradient: LinearGradient(
                      colors: [
                        cs.primaryContainer,
                        cs.tertiaryContainer.withValues(alpha: 0.65),
                      ],
                    ),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        children: [
                          Icon(
                            Icons.menu_book_rounded,
                            size: 28,
                            color: cs.onPrimaryContainer,
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Text(
                              'Architecture, Permissions & Efficiency Guide',
                              style: Theme.of(context).textTheme.titleLarge
                                  ?.copyWith(
                                    color: cs.onPrimaryContainer,
                                    fontWeight: FontWeight.w800,
                                  ),
                            ),
                          ),
                        ],
                      ),
                      const SizedBox(height: 8),
                      Text(
                        'Active on this device: $modeText · Go core v$goVer'
                        '${caps['all_files_access'] == true ? ' · All Files granted' : ''}'
                        '${caps['termux_installed'] == true ? ' · Termux detected' : ''}',
                        style: TextStyle(color: cs.onPrimaryContainer),
                      ),
                    ],
                  ),
                ),
                TextField(
                  onChanged: (v) => setState(() => query = v),
                  decoration: const InputDecoration(
                    prefixIcon: Icon(Icons.search),
                    hintText: 'Search modes, battery, Wi-Fi Direct, SAF, Termux, targetSdk…',
                  ),
                ),
                const SizedBox(height: 12),
                Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: [
                    for (final t in _topics)
                      ChoiceChip(
                        label: Text(t.$2),
                        selected: topic == t.$1,
                        onSelected: (_) => setState(() => topic = t.$1),
                      ),
                  ],
                ),
                const SizedBox(height: 8),

                if (_showSection(
                  'modes',
                  'privilege modes root shizuku standard su uid 2000 nearby_wifi_devices location permissions verify safety',
                )) ...[
                  _sectionHeader(
                    context,
                    Icons.admin_panel_settings_outlined,
                    'Privilege Modes & Required Permissions',
                    'How Covey adapts to Root, Shizuku, or unprivileged Android',
                  ),
                  _infoCard(
                    context,
                    title: 'Add-ons: only what you use',
                    badges: const [
                      ('Per device', true),
                      ('Data is kept', false),
                    ],
                    summary: 'A new Covey only connects your devices (Home, Devices, Networks), and on Android it also has the local Termux terminal. Everything else is an add-on you turn on in Settings → Add-ons.',
                    rows: const [
                      (
                        'Main add-ons and their extras',
                        'Files, Agents, Text Share and Monitoring get their own tab when on (behind More on a narrow phone). Extras belong to a main add-on and never get a tab: Folder sync, Vaults, Media streaming and Public shares in Files; Run agents here and each agent CLI in Agents. Remote terminal, Remote desktop, Device actions, Set up over SSH, Backup, Voice and Developer tools appear where they are used. Turning a main add-on off names the extras that go with it.',
                      ),
                      (
                        'Using and sharing are separate',
                        'Files lets you open other devices. Browse this device and Receive files let others reach this one, and only those you allow under Device access. The same holds for Text Share, Monitoring and Agents: you can chat with agents on a laptop without running any on the phone. Turning an add-on on never gives another device access.',
                      ),
                      (
                        'What off means',
                        'The other device is refused at once, also in the middle of a transfer or chat, and also when it runs an earlier Covey. Files, vaults, chats, sign-ins, sync pairs and permissions stay on this device for when you turn the add-on on again. An off add-on runs nothing in the background, and its program is deleted. Covey also stops showing what belongs to it: permissions of paired devices, network services, menus and, on Android, Covey in the share sheet (Text Share), in Accessibility (Remote desktop) and in the notification categories. A paired device’s page says which add-ons that device does not have.',
                      ),
                      (
                        'After an update',
                        'A device that had Covey before add-ons keeps everything it had and downloads the programs for it. Only Monitoring is new and starts off. Going back to an earlier Covey works too: it ignores the choices. If they cannot be read, services stay off while connections keep working, and Add-ons offers Restore previous choices.',
                      ),
                      (
                        'What is downloaded',
                        'Each add-on is a program of its own that Covey downloads when you turn it on (about 6 to 10 MB), starts when it is needed and deletes when you turn it off. The sync engine, GPU readings and the files for setting up other computers are separate downloads too. Every program brings its own copy of Covey’s connection code, so many add-ons take more space than one program would. Updates come with a new Covey and wait for unmetered data. This works the same on Android and needs no install questions; the screens themselves stay in the app there.',
                      ),
                      (
                        'Repositories',
                        'Add-ons and plugins come from repositories, as in apt on Ubuntu. Covey brings its own; under Settings → Add-ons → Repositories you can add as many others as you like by address (a GitHub project’s page works too; Covey then reads the packages of its newest release), switch one off or remove it. Everything a repository offers then appears in Add-ons, where Install downloads and installs it. Covey remembers the key a repository had when you added it and refuses packages signed with any other. Removing a repository keeps what you installed from it.',
                      ),
                      (
                        'Plugins from others',
                        'Anyone can write a plugin: commands, a page, something that runs in the background, or a new way to connect devices. A plugin runs with Covey’s own rights, so it can read your files and use the network. The signature shows who made it, not that it is safe. Add only repositories you trust. Only Covey’s own key can deliver Covey’s own parts, and plugins are updated only when you say so.',
                      ),
                      (
                        'Connections are add-ons too',
                        'Only direct LAN connections over TCP are built in. Tailscale, WireGuard, Covey relay and any link from a plugin are installed from Add-ons → Connections, and Networks shows them only then. Covey encrypts and checks the other device itself inside every link, so a link never has to be trusted with your data. A link’s program runs only while there is a tunnel or relay to use, which costs a few megabytes of memory for each. Phone wake-ups come with Covey relay.',
                      ),
                      (
                        'Without internet',
                        'Add-ons → Downloaded packages lists what is stored here. Install from a file or Get from a paired device work without internet.',
                      ),
                      (
                        'Linux with and without the app',
                        'Covey for Linux comes with the app or as the slim program alone. On a slim one, covey install gui adds the app and covey remove gui takes it away again. covey install NAME and covey remove NAME do the same for an add-on.',
                      ),
                      (
                        'Themes',
                        'Settings → Appearance → Theme → Import theme reads a small file with a name and one colour, such as {"version":1,"name":"Ocean","seed":"#1E88E5"}, and shows both brightnesses before you apply it. A theme file cannot carry code, fonts or web addresses.',
                      ),
                      (
                        'Root, Shizuku and Standard',
                        'Add-ons and packages work the same in all three, with no speed or battery difference. Permissions & setup asks for phone storage only while Files or Run agents here is on, and for the microphone only while Voice is on. Monitoring reads memory everywhere; CPU and GPU readings on Android depend on what the phone lets apps read, as in the terminal’s status band.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: '1. Root mode (UID 0)',
                    badges: const [
                      ('Highest Link Control', true),
                      ('Live su -c id -u Check', false),
                    ],
                    summary: 'When enabled in Settings, Covey verifies live root on every Settings/capability read and automatically disables the toggle if root is removed.',
                    rows: const [
                      (
                        'Permissions & auto-grant',
                        'Superuser grant (Magisk / KernelSU / APatch). On launch or when Root access is enabled, Covey automatically grants runtime and special app permissions (MANAGE_EXTERNAL_STORAGE, ACCESS_FINE_LOCATION, NEARBY_WIFI_DEVICES, POST_NOTIFICATIONS, CAMERA, REQUEST_INSTALL_PACKAGES) via su. Android Nearby/Location prompts are bypassed for shell link control.',
                      ),
                      (
                        'Connection strategy',
                        'Runs cmd wifi start-lohs (-b 5/-b 6 -w 80), cmd wifip2p create-group-with-config (5 GHz + P2P HAL reset recovery), cmd wifi connect-network, and ip -4 neigh lookups. Supports kernel WireGuard module on rooted/supported peers.',
                      ),
                      (
                        'File manager & Termux monitor strategy',
                        'Does NOT use root to browse files or touch /system, boot/AVB/verity, or SELinux. Keeps file serving inside owner-approved app/Downloads/SAF/Termux scopes. The terminal\'s status band (beside the gesture bar, or above the terminal on phones without one; Terminal settings → Meters and tmux buttons) reads CPU (/proc/stat) and GPU sysfs (ged/gpufreqv2/kgsl) via one persistent su shell only while Root access is enabled, plus Binder MemoryInfo for RAM.',
                      ),
                      (
                        'Notification-free Termux sessions',
                        'Open tmux tabs keep Termux, SSH and enabled agent connections active after removing Covey from Recents. Reopen Termux to attach again or use Stop Termux in the notification to close the workspace. Standard, Shizuku and Root use the same foreground service without a wake lock. The optional Root supervisor can also preserve the terminal client and recent output under its original app UID and security context. Android force-stop ends the app and its sessions.',
                      ),
                      (
                        'Package-adaptive Termux & sudo/tsu',
                        'sudo and tsu request Android superuser access and restore the app’s Termux environment for the requested command. sudo su opens a root shell with the same tools. Use pkg, apt and dpkg as the regular Termux user. As in the Termux app, the shell sets no LD_LIBRARY_PATH and preloads Termux’s own termux-exec, which runs scripts that have no #! line and starts Android’s own programs (am, pm, cmd, app_process, dumpsys) without Termux’s libraries, so tools such as Shizuku’s rish work.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: '2. Shizuku mode (ADB Shell UID 2000)',
                    badges: const [
                      ('Recommended Non-Root', true),
                      ('No Root Required', false),
                    ],
                    summary: 'Runs privileged shell commands via Shizuku.newProcess without rooting the phone.',
                    rows: const [
                      (
                        'Permissions & auto-grant',
                        'Shizuku service running (via Wireless Debugging / USB ADB) + user permission grant inside Shizuku app. When Shizuku access is active, Covey automatically grants runtime permissions (pm grant) and All Files / Install Unknown Apps app-ops (appops set) without root.',
                      ),
                      (
                        'Connection strategy',
                        'Uses cmd wifi & cmd wifip2p for 5 GHz Hotspot / Wi-Fi Direct creation and automatic peer Wi-Fi join + forget-network cleanup.',
                      ),
                      (
                        'File manager & Termux monitor strategy',
                        'Unprivileged storage APIs for Internal storage and SAF. When Root is off, the status band\'s CPU meter falls back cleanly to Shizuku (/proc/stat), while GPU sysfs remains disabled if kernel permissions restrict UID 2000 to Root.',
                      ),
                      (
                        'shudo: shell-user commands in Termux',
                        'shudo COMMAND runs COMMAND as Android\'s shell user, like adb shell COMMAND, for example shudo pm install app.apk, shudo am start --windowingMode 5 -n pkg/.Main or shudo cmd package list packages. Covey runs it through its own Shizuku permission, so rish is not needed. Pipes run in your shell (shudo pm list packages | grep covey); run a whole pipeline as the shell user with shudo sh -c. Covey serves it on a private socket that accepts only its own Termux. With Root and no Shizuku it uses su 2000. Without either, it runs over Settings → Local ADB (adb shell), so shudo works in Standard mode once Local ADB is connected. Turn it off with Shell-user commands under Shizuku features or Root features. If Shizuku itself was started with root, commands run as root.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: '3. Standard mode (No Root, No Shizuku)',
                    badges: const [
                      ('Works Out of the Box', true),
                      ('Strict Android APIs', false),
                    ],
                    summary:
                        'Uses pure public Android APIs and never calls su.',
                    rows: const [
                      (
                        'Permissions & startup wizard',
                        'On first launch in Standard mode, Covey opens the Permissions setup wizard (also in Settings → Permissions & setup) to request runtime permissions (ACCESS_FINE_LOCATION, NEARBY_WIFI_DEVICES on Android 13+, POST_NOTIFICATIONS, optional CAMERA for QR pairing) and open Android settings for All Files Access (MANAGE_EXTERNAL_STORAGE on Android 11+, or storage runtime permissions on Android 9–10).',
                      ),
                      (
                        'Connection strategy',
                        'Uses WifiManager.startLocalOnlyHotspot, WifiP2pManager.createGroup (5 GHz preference + auto-band fallback), and Android 10+ WifiNetworkSpecifier for peer Wi-Fi joins. Android OS controls exact AP credentials & channel.',
                      ),
                      (
                        'File manager & Termux monitor strategy',
                        'Same scoped storage providers (Internal, MANAGE_EXTERNAL_STORAGE if granted, and persistable SAF trees). The status band keeps RAM active via Binder MemoryInfo while disabling CPU & GPU monitors until Root or Shizuku is enabled.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'What Root adds over Shizuku & Standard (Efficiency, Battery & Extra Features)',
                    badges: const [
                      ('Shortest 5/6 GHz Airtime', true),
                      ('Instant ARP & HAL Recovery', false),
                    ],
                    summary: 'Root improves direct wireless link bring-up, channel selection, and kernel tunnel efficiency—while never bypassing file/system safety rules.',
                    rows: const [
                      (
                        'Channel & airtime battery savings',
                        'Forces 5 GHz (or 6 GHz) 80 MHz on the very first AP/P2P attempt (cmd wifi start-lohs -b 5 -w 80 / cmd wifip2p 5745 MHz) instead of retrying or falling back to crowded 2.4 GHz; shorter radio transmission time per GiB reduces battery heat and drain.',
                      ),
                      (
                        'Faster neighbor discovery (fewer radio wakeups)',
                        'Root ip -4 neigh reads AP/P2P peer IPs instantaneously when unprivileged netlink is restricted, cutting repeated 3–5s mDNS multicast wakeups.',
                      ),
                      (
                        'MediaTek / driver P2P HAL reset',
                        'Recovers busy p2p0 sockets automatically (reason 2 reset) when switching between Hotspot and Wi-Fi Direct without manual Wi-Fi toggles.',
                      ),
                      (
                        'Kernel WireGuard option',
                        'On rooted/supported peers, native kernel WireGuard avoids userspace wireguard-go packet-copy CPU cycles and battery draw.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'What Shizuku adds over Standard mode',
                    badges: const [
                      ('Zero-Prompt Automation', true),
                      ('No Superuser Required', false),
                    ],
                    summary: 'Bridges almost all of Root\'s network-automation convenience onto stock unrooted phones using ADB shell privileges (UID 2000).',
                    rows: const [
                      (
                        'Clean Wi-Fi join & forget',
                        'cmd wifi connect-network and forget-network join and tear down temporary Hotspot/Direct SSIDs silently, avoiding WifiNetworkSpecifier popups and sticky OS saved networks.',
                      ),
                      (
                        'No location/nearby runtime popups',
                        'Executes cmd wifi / cmd wifip2p directly without triggering foreground ACCESS_FINE_LOCATION / NEARBY_WIFI_DEVICES permission prompts.',
                      ),
                      (
                        'Battery edge over Standard Hotspot/Join',
                        'Exact band/width arguments (-b 5 -w 80) and deterministic teardown prevent lingering 2.4 GHz sessions.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Same speed & battery without Root or Shizuku',
                    badges: const [
                      ('Equal Bulk Speed', true),
                      ('Zero Privilege Needed', false),
                    ],
                    summary: 'Once a link is connected or a storage permission is granted, unprivileged mode matches Root/Shizuku throughput and battery efficiency.',
                    rows: const [
                      (
                        'Bulk file manager (All Files Access / MANAGE_EXTERNAL_STORAGE)',
                        'Reads and writes /storage/emulated/0 directly via kernel syscalls + streaming tar + XXH64. Root gives zero file-transfer speed advantage over All Files Access or App-Private storage.',
                      ),
                      (
                        'Wired ADB over USB & existing Wi-Fi LAN',
                        'All three tiers use the same unprivileged TLS 1.3 and streaming transfer code. Link quality, storage and device load determine actual throughput and battery use.',
                      ),
                      (
                        'Userspace WireGuard & app-private Tailscale (tsnet)',
                        'Operates identically across all 3 tiers using app-owned UDP/netstack sockets with zero VpnService or Root dependency.',
                      ),
                      (
                        'Go binary hot-swap (targetSdk = 28)',
                        'Unpacked updates in filesDir/hotbin execute cleanly on unrooted Standard devices just like Root/Shizuku.',
                      ),
                    ],
                  ),
                ],

                if (_showSection(
                  'connections',
                  'connections battery efficient wired usb adb wifi lan direct hotspot 5ghz 6ghz wifi 6 channel 161 5805 80mhz 160mhz iw reg us regulatory wireguard tailscale derp ssh relay covey-relay mobile data cloud local-only outbound rules network-rule process network terminal traffic firewall vpn gateway',
                )) ...[
                  _sectionHeader(
                    context,
                    Icons.bolt_outlined,
                    'Networks, Monitoring & Battery Efficiency',
                    'Agent uses mTLS; ordinary SSH uses SSH authentication. File verification uses XXH64.',
                  ),
                  _infoCard(
                    context,
                    title: 'Connections, transports and links',
                    badges: const [],
                    summary: 'Networks (the Wi-Fi icon in the top bar) manages this device. A device’s Connections tab manages how the two devices communicate.',
                    rows: const [
                      (
                        'Outbound rules for paired devices',
                        'In Termux, use covey network-rule PEER FEATURE deny to block a feature such as chat, files or ssh from reaching that device. Use all for the whole device. Use allow to clear a rule, and covey doctor PEER to see what is blocked. Rules apply to new requests and connections. Standard, Shizuku and Root use the same gateway, with the same transfer engine and battery behavior. Programs you run in Termux use their own connections.',
                      ),
                      (
                        'Termux and agent process traffic',
                        'Settings → Process network applies address rules to Covey’s own programs. Standard and Shizuku use the same optional app-only VPN for TCP and UDP and share the same speed and battery cost. It uses Android’s VPN slot. Root firewall skips userspace packet forwarding and keeps the VPN slot free, which saves copy work. The local proxy is available in every tier for programs that honor proxy settings. On Linux, new managed sessions can be monitored by systemd and filtered with nftables.',
                      ),
                      (
                        'SSH backends',
                        'Agent SSH, Tailscale SSH and Termux LAN OpenSSH :8022 have independent incoming controls. Switching a server off does not disable the SSH client or other backends.',
                      ),
                      (
                        'Paired Agent SSH',
                        'Uses the paired mTLS identity automatically: no password, key picker or fingerprint confirmation. The receiving owner separately allows SSH for that paired device: the SSH row of its Access card and the switch on its Connections tab change the same permission, whether the device follows tags and rules or has its own grant. Agent SSH switched off under Networks → Services refuses every terminal. File access alone does not grant a shell. Revoking approval closes Agent SSH sessions.',
                      ),
                      (
                        'SSH devices',
                        'Save an ordinary SSH host without installing an agent. Verify its host key through a trusted source. Passwords and key passphrases remain session-only. SFTP Files is optional and independent of terminal access. Check host & links probes active interfaces over the verified SSH account without assuming an Agent.',
                      ),
                      (
                        'Visibility',
                        'Unsupported providers and absent USB cables are omitted from normal peer choices. Unchecked peer capabilities appear as support unknown with a Check support action and last-checked age. Offline paired devices remain saved; failed discovery never proves an agent was uninstalled.',
                      ),
                      (
                        'Where setup belongs',
                        'Choose the peer before hosting or joining a hotspot or Wi-Fi Direct group. Network settings → Connection availability turns each provider on or off: Direct TCP, Tailscale, WireGuard, Covey relay, ADB tunnels and each link kind. A route that is off is neither offered nor used (the agent leaves the relay when Covey relay is off); radios are never switched silently.',
                      ),
                      (
                        'Standard',
                        'Public Android APIs, consent dialogs and manual network settings. Agent SSH, tsnet, OpenSSH and direct app traffic do not need Root or Shizuku.',
                      ),
                      (
                        'Shizuku',
                        'A live authorized shell grant can automate supported hosting and joining operations. It cannot bypass all Android restrictions or access arbitrary private app data. Lost grants fall back to Standard instructions.',
                      ),
                      (
                        'Root',
                        'Live verified, explicitly enabled Root can automate additional supported network setup and app lifecycle operations. It does not authorize protected system changes. Root is optional.',
                      ),
                      (
                        'Equal speed and battery',
                        'The same app-private TCP, mTLS, SSH and userspace overlay data paths have identical permissions and efficiency in Standard, Shizuku and Root. Privilege can reduce manual setup steps; it does not inherently make transfers faster or save power.',
                      ),
                      (
                        'Overlays on local links',
                        'Do not hide a usable overlay merely because a hotspot or Wi-Fi Direct exists. Prefer direct local TCP; show the real underlay, direct/relay status and costs. Every connection and link is usable for any transfer; nothing asks for approval or treats a network as metered.',
                      ),
                      (
                        'Standard hotspot setup',
                        'When Android cannot preserve a control link or accept custom hotspot credentials, Covey shows the actual network name/password for the peer to join manually. It verifies the paired identity before committing. Root/Shizuku can automate only the operations their live grants permit.',
                      ),
                      (
                        'Timed restoration',
                        'New compatible peers coordinate with a two-minute lease. The receiving Agent owns its restore deadline independently of the network connection. The local Android controller or desktop watcher owns a second deadline. Interrupted operations remain recoverable. Android force-stop can defer local cleanup until the app runs again; it is not a guaranteed background execution mechanism.',
                      ),
                      (
                        'SSH device association',
                        'Explicitly associate an SSH account only with the same verified paired device. The device then appears once, while the SSH host key and Agent identity remain separate trust records. Association grants no new permissions.',
                      ),
                      (
                        'Device access, tags & ACL rules',
                        'Open a paired device to see and change what it may use on this device: files (none, browse, or browse and download), remote desktop (off, view, control), terminal and commands (one switch: allowing the terminal allows running commands), agents, Quick Share, folder sync, Termux files, agent actions, link setup and alerts. A device paired in the app with an invitation or the approval dialog starts with every row off on both devices (its relay level stays as the invitation set it); devices installed over SSH keep the earlier defaults because nobody is at a screen there. Changing any row decides for that device alone. Tags (such as tag:trusted or tag:family) label many devices at once, and ACL rules say what a tag may use; a device with no setting of its own follows them. When rules are enabled they are default-deny and an explicit Deny wins. Groups, tags and rules share one screen: Devices → Access. A device’s page also shows its relay level (Off, Limited or Trusted) when this device owns a Covey relay, and changes it there. Tailscale tags are separate: Covey reads tag:trusted only once, when pairing from your tailnet.',
                      ),
                      (
                        'Battery and quick terminals',
                        'Home’s top bar keeps to Networks, Settings and a More menu (⋮) with Find a device and Stay reachable offline (its switch and what it is doing now); the page below keeps to status and shortcuts. Files includes Vaults and Synced folders. Settings → Appearance → Navigation hides tabs without turning anything off; Settings → Add-ons turns services on and off. Quick agent chats lists your three newest agent chats (a tap opens one). Quick terminals start with this device’s Workspace (terminal tabs, Files and browser), then the two devices you connect to most often from Covey’s terminal. The shortcuts use the device’s existing SSH settings. Battery readings appear for reachable paired devices that report a battery. Quick terminals show running Covey agents and sessions waiting for approval when the remote device shares Agents with you. Android reads battery status the same way in Standard, Shizuku and Root, with no extra permissions, speed or battery advantage from elevated access.',
                      ),
                      (
                        'Bluetooth',
                        'Not implemented as a usable route. RFCOMM streams and BLE GATT need separate adapters; Bluetooth pairing alone does not provide TCP/IP.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Networks',
                    badges: const [],
                    summary: 'Open Networks from the Wi-Fi icon to manage this device. Open Devices → select a device → Connections to choose a route, test it, or set up a link with that device.',
                    rows: const [
                      (
                        'Services · L7',
                        'Inspect the Covey agent, mTLS agent SSH, and local SSH listeners. Paired devices can open a direct Termux/shell SSH session over the Covey mTLS agent on any verified transport without enabling port 8022 or Tailscale SSH, with identical speed and battery cost in Standard, Shizuku and Root. Tailscale SSH uses Tailscale. Termux OpenSSH binds non-loopback, non-Tailscale interfaces on port 8022 with public/private key auth only. The paired device’s Overview has verified route selection and Speed test. Use Connections for SSH access and manual ADB reverse, hotspot, and Wi-Fi Direct setup.',
                      ),
                      (
                        'Transports · L3/L4',
                        'Direct TLS uses a connected local IP interface. WireGuard on Android shares the LAN setting and may keep Wi-Fi while hosting a direct link. Tailscale follows the Android default internet link when available or system routing on Linux. Check Direct or Relay under the paired device.',
                      ),
                      (
                        'Links · L1/L2',
                        'Set up a hotspot or Wi-Fi Direct with a peer from its Connections tab. Networks → Links shows local interface status and lets you bind the Direct TCP listener to an existing local interface. Mobile data is shown for awareness and stays outside Direct TLS. USB networking needs an IP interface. USB ADB needs an authorized Android-to-computer data connection and its own reverse tunnel.',
                      ),
                      (
                        'Using a hotspot already on',
                        'On Android 16 and later, Links identifies system Wi-Fi tethering from Android’s interface reports, even when the hotspot uses a Wi-Fi interface such as wlan2. Earlier versions recognize conventional hotspot interface names. A device connected to that hotspot over Wi-Fi uses the link automatically; use Links only to prefer one of several local links. Detection and direct transfer use the same APIs, speed and battery cost on Standard, Shizuku and Root.',
                      ),
                      (
                        'Hosting the hotspot and the relay',
                        'A phone that hosts the hotspot keeps its relay, Tailscale and WireGuard on mobile data. Android 16 marks the phone’s own hotspot as a local-only network with no internet, so Covey does not tie its agent to that network, and Android still sends hotspot traffic to the hotspot. Other Wi-Fi networks and joined Wi-Fi Direct groups stay tied to their network. This works the same on Standard, Shizuku and Root, at the same speed and battery cost.',
                      ),
                      (
                        'Links this phone hosts',
                        'When this phone shares its connection, over its hotspot, USB, Bluetooth or Ethernet tethering, the agent listens on that link by itself. Covey asks Android which interfaces it is tethering (the tethering callback on Android 16 and later, the tether-state broadcast before), so it does not depend on interface names, and it uses the address and subnet the link has at that moment, so any phone as hotspot and any subnet work. Devices on the link find each other by local discovery. A hosted link reaches only the devices this phone shares with, and they still need pairing and mutual TLS. Every link is used without asking. The agent listens on the link you last chose in Links while it is up, else the Wi-Fi in use, else any other network this phone joined (another Wi-Fi, Ethernet or USB to a computer), else the first hosted link, hotspots first; a second hosted link gets the direct listener for incoming connections. This works the same on Standard, Shizuku and Root, at the same speed and battery cost.',
                      ),
                      (
                        'Finding a device after a network change',
                        'Every Covey agent listens on port 8731 on its LAN address (another port only when 8731 is taken), so an address saved on one network stays valid after a rebind. When a device joins a new network, its agent looks for each paired device at once, and every dial tries together: saved addresses on this subnet, the same hosts and the default gateway on 8731 (a phone that hosts the hotspot is the laptop’s gateway, and phone hotspots often drop the multicast that local discovery uses), and local discovery. Each request carries the caller’s own agent address, so the other side learns it too. Addresses on other networks are skipped, and an address that refuses a connection is forgotten. Without internet, relays use their last known addresses, and Covey says “no internet on this network” instead of a list of timeouts. Android hides its route table from apps, so the app reports the gateway itself. This works the same on Standard, Shizuku and Root, at the same speed and battery cost. `covey doctor` shows interfaces, the agent’s address, relay DNS and what answers on this network.',
                      ),
                      (
                        'One SSH identity per device',
                        'Each device has one SSH host key, kept in Covey’s own data. Covey’s SSH over its encrypted link, Tailscale SSH and Covey’s OpenSSH on port 8022 all present it, so signing in to Tailscale for the first time, signing out, or joining another tailnet never changes what ssh sees. A paired device reports its key over its pinned identity, and the other device writes it into Covey’s known_hosts under the device’s alias, which every route to it uses: ssh neither asks nor warns when the route changes between Covey and Tailscale. This works the same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Transfers and Wi-Fi power saving',
                        'While Covey moves data over a LAN link (more than about 256 KiB/s of its own traffic), Android holds Wi-Fi low-latency and high-performance locks and keeps the CPU awake, and releases them after 10 quiet seconds. Without them, Wi-Fi power saving sleeps between beacons, and a phone on Wi-Fi measured 0.2 s round trips and a few hundred KB/s. The locks need no permission beyond Wi-Fi state, so Standard, Shizuku and Root behave the same. Android honours the low-latency lock only while Covey is on screen. On a laptop, Wi-Fi power saving and a Bluetooth audio headset on a 2.4 GHz network each cut throughput sharply; `covey doctor` warns about power saving.',
                      ),
                      (
                        'Rejoining a Wi-Fi',
                        'Android gives a Wi-Fi a new network handle, and often a new address, each time you rejoin it, for example after a phone hotspot is turned off and on. Covey keeps a link you chose in Links for the same Wi-Fi name. Any other Wi-Fi is used at once as well. Android reports the name only while Covey has location access, which works the same on Standard, Shizuku and Root; without it, Covey uses the Wi-Fi in use.',
                      ),
                      (
                        'Setup permissions and efficiency',
                        'Root permits additional radio controls and unattended setup on supported hardware. Shizuku automates setup where Android grants shell access. Standard can use Android’s hotspot and Wi-Fi Direct APIs and may prompt for permission. After setup, the same link and transfer engine have the same throughput and battery efficiency in all three modes.',
                      ),
                      (
                        'Screen and monitoring',
                        'Open Live traffic on Home for agent totals, proxy destinations and visible app and Termux sockets. Standard and Shizuku get the same app and agent counters at the same speed and battery cost. If Android restricts socket visibility, opted-in Root diagnostics can read more socket addresses and available TCP counters. Opening this screen samples diagnostics while it is active. Networks holds link and agent settings.',
                      ),
                      (
                        'Battery & CPU',
                        'Open Battery & CPU diagnostics in Settings to sample usage on demand. Standard, Shizuku and Root use the same app CPU counter, Android UID traffic counters, device battery readings and readable process CPU samples. Root shell diagnostics adds Android’s available UID battery estimates, wakeup alarms and partial wake lock duration. Android does not attribute network-triggered device wakeups to individual Covey requests or shell tools here.',
                      ),
                      (
                        'Local SOCKS5 proxy',
                        'Enable it under Networks → Transports → Tailscale → Manage Tailscale and configure the other app to use the displayed loopback address. In all three privilege tiers an Android foreground service keeps the proxy available after leaving Covey. The service requests no CPU wake lock. Doze can restrict network access. Use Stop proxy in its notification to end proxy sessions.',
                      ),
                      (
                        'Termux by privilege tier',
                        'Standard, Shizuku and Root run ordinary Termux commands directly at the same speed and power cost. Packages run unmodified from Termux’s own folders, with Termux’s termux-exec preloaded as in the Termux app. APT keeps packages in the app-private prefix. Termux installs Fish, tmux, OpenSSH, Starship, Fastfetch, zoxide and ncdu when it opens. All three modes can leave tmux running without a wake lock.',
                      ),
                      (
                        'SOCKS5 usage',
                        'Home shows bytes and recent connected destinations from in-memory counters for the current proxy listener. Root shell diagnostics can identify active local TCP clients by Android UID when the kernel exposes their sockets. Shared UIDs may represent more than one package. Standard and Shizuku use the same proxy and byte counters.',
                      ),
                      (
                        'Pairing & adding devices',
                        'Keep Covey open on both devices. A valid invitation (QR or code) is itself the inviting device’s approval: scan or paste it, confirm the fingerprint, and both devices are paired with no second tap, with the same default access as ticking full device storage in the approval dialog. An invitation is single-use and expires in five minutes. A device that owns a relay setup can switch on Allow pairing over a relay in Show my invitation to give the new device limited relay access, so it can pair when no direct connection works. On the joining device, Scan or enter invitation → Connect via offers Direct, Tailscale and Covey relay: Covey relay sends the pairing request through the inviter’s relay and needs an invitation that carries a relay pass (the short code never does), and Direct falls back to that relay by itself when no direct route works. Devices separates Direct (Covey agent peers, nearby Wi-Fi devices, and revoked devices) from SSH (saved SSH-only hosts). Add Device offers Scan or enter invitation, Show my invitation, Nearby Covey agent, Install over SSH and SSH-only device. Nearby Covey agent connects to a running Covey agent. Install over SSH pairs the running Android app after you verify its SSH host key. On Linux it uses sudo or a root login to enable the unprivileged user service and pair automatically. SSH-only device saves the verified SSH account. Choose Direct or Tailscale before entering an endpoint. Android invitation codes include the app node address when Tailscale is connected. Tailscale lists online devices and can use a username alone when the host enables Tailscale SSH. Direct SSH requires a username and password or private key. Any saved SSH host can be upgraded to a paired Agent device. Open a saved SSH device to reinstall a managed Linux agent while keeping its pairings, or uninstall its agent and pairing data. Both work with the verified SSH account. From Nearby Covey devices, Pair via Tailscale appears when the receiver’s Covey key matches over Tailscale. The Tailscale hostname can differ from the device name. The receiver chooses allowed tags in Devices → Access → Tags & rules → Tailscale pairing tags. A verified tag:trusted is allowed by default and can use all enabled services, subject to explicit deny rules and operation-specific safety controls. Other allowed tags can pair and use the normal service rules. The same paired key works over Direct. On Android, outbound connections to known Tailscale addresses can use the active Android VPN when Covey is included. Incoming tag verification uses the Covey app node on Android. These pairing and routing features use the same path in Standard, Shizuku, and Root, with no additional speed or battery advantage from elevated privileges.',
                      ),
                      (
                        'The daemon is the boss; upgrades',
                        'On a Linux computer the Covey agent service (covey-agent) is what other devices connect to: it restarts after any exit, starts at login and survives logout, and migrates its own state when it starts, so closing the app or the tray icon changes nothing. Opening the app only starts the service if it is installed but stopped. After any upgrade, even from 0.0.9 straight to a much newer version, every pending migration step runs once, in order. They run in the foreground: when the app opens after an update it shows Finishing the update with each step and opens once they are done (a failed step can be retried, or skipped until the next launch), and an in-app Linux update migrates with the new agent before it restarts the service. On Android the agent always leaves them to the app. A Linux agent with no app opened (a headless install) still migrates when it starts. A fresh install runs them on empty state.',
                      ),
                      (
                        'Keeping Covey running in the background (Android)',
                        'The permissions setup starts with Unrestricted battery use; without it Android can freeze Covey while the screen is off, even with its notification showing. On Vivo/iQOO, Xiaomi/Redmi/POCO, Oppo/Realme/OnePlus, Huawei/Honor and Samsung there is a second maker switch (auto-start / background activity) that Android cannot read, so Covey opens that page and counts it done once you have seen it. Also lock Covey in the recent apps list on those phones. Standard, Shizuku and Root need the same switches; Root or Shizuku do not make the maker freezer go away.',
                      ),
                      (
                        'Firewall on Linux',
                        'Phones change address, so Covey opens its agent port (TCP 8731) for every address and interface instead of one subnet. It recognises ufw, firewalld, iptables and nftables. The daemon does it at start when no password is needed; otherwise Home shows Open port and asks once. Install over SSH does it on the target. Without it a phone on a new network cannot connect directly and falls back to the relay, which is slower. Rules in iptables or nftables last until reboot unless your distribution saves them. `covey-core firewall status|open|close` does the same from a terminal.',
                      ),
                      (
                        'Device groups',
                        'Devices → Access → Groups holds the groups a device is placed in. Normal devices (Owner) get everything, Support gets browsing, viewing, Quick Share and alerts, and Hidden keeps a device out of the main list (it sits under a collapsed Hidden devices tile and has no access). You can add your own groups and choose their access. Right after a device is added by invitation, nearby pairing, install over SSH, introduction or as an SSH-only host, Covey asks which group it belongs in. Changing a group’s access updates its members. Groups work the same in Standard, Shizuku and Root.',
                      ),
                      (
                        'Install over SSH without questions',
                        'The installing device decides everything up front: the group, whether the Covey desktop app (and its panel icon) goes on the target or only the background agent (right for VMs with no display), the relays and their class, the tag, and what the installer may do on the target. Nothing is asked on the target and no second approval is needed. Ghost mode (agent only) picks all of it at once: only the agent as a systemd user service, no app or panel icon, every access for the installing device, folder sync control and all your relays.',
                      ),
                      (
                        'What the new device gets',
                        'Add-ons and plugins there is Automatic at first: the connections this device has, and what your add-ons need on the other side. Same as here copies this device’s add-ons, plugins and settings. The button beside it opens the list to choose each one, change a plugin’s settings and save it all as a preset for next time. The packages travel with the installation, so nothing has to be set up on the new device. Plugin settings can hold passwords; a saved preset keeps them on this device.',
                      ),
                      (
                        'Pair through a device you already trust',
                        'If device X is paired with your phone and the phone is paired with your laptop, open X on the phone and choose Pair with my other devices → Laptop. The phone vouches for each to the other, so no second invitation is needed. It needs the Introduce my other devices access (device page → Access → More) on both X and the laptop. Each side gets at most the access the phone has there, never the right to introduce further, and a revoked device is never re-paired this way. You can take an introduction back from the same phone; LAN and Tailscale addresses the phone knows are passed on as hints, and only a live connection proves them.',
                      ),
                      (
                        'Pairing permissions and efficiency',
                        'Standard, Shizuku and Root use the same foreground Wi-Fi discovery and TLS pairing, with the same speed and battery use. Android asks for camera access when you open the scanner, and the camera stops when you leave it. Paste the code if camera access is unavailable. Android uses the current Wi-Fi automatically. Select a network in Networks when multiple local networks require a choice.',
                      ),
                      (
                        'Network settings',
                        'Open the gear in Networks to choose automation for the next direct link. Global Settings grants Root and Shizuku access. Root direct-link setup covers hosting and joining. Shizuku has separate hosting and Wi-Fi join switches. Each operation prefers enabled Root, then enabled Shizuku, then Standard. Turn off both applicable switches to use Android’s prompts. Stop or disconnect an active direct link before changing setup mode.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Choosing a connection',
                    badges: const [],
                    summary: 'Select the connection, transport, and compatible verified link in the device’s Overview. Use Connections to set up links, manage access and fallback, and inspect route details.',
                    rows: const [
                      (
                        'Relays for every approved device',
                        'A device paired with a short code, Nearby or an introduction does not learn your relays from the pairing. When your relay owner connects to such a device it has approved for relays, or when you choose its relay class, the owner hands over the relays and the device connects to them; it accepts relays only from the owner itself. Home checks the relay too when a device’s saved direct route is gone, for example after switching to mobile data, if that device allows route fallback. This works the same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Automatic recovery',
                        'Automatic routing prefers authenticated direct LAN, then your Covey relay, then Tailscale, then WireGuard. A device lists its relay route only when the relay is on here and the other device answers through it. While Device Details is open it checks for a direct route even when the peer changes networks and this device stays put. An explicit transport preference takes precedence. A preferred local link type follows the interface across Wi-Fi networks. The same route policy applies in Standard, Shizuku and Root.',
                      ),
                      (
                        'Interrupted downloads',
                        'An active download waits for the current connection or another route, then resumes from saved bytes. The app keeps the partial download if the wait expires. Standard, Shizuku and Root use the same streaming and recovery code, with the same transfer efficiency.',
                      ),
                      (
                        'Tailscale and cellular bulk routes',
                        'Transfers use any route: direct Wi-Fi or LAN, Covey relay, Tailscale, WireGuard or mobile data, with no per-device approval and no metered-network handling. Let Wi-Fi return automatically or choose another connection during recovery to switch to Wi-Fi Direct or a hotspot. Standard, Shizuku and Root use the same streaming path.',
                      ),
                      (
                        'Connection setup',
                        'Open Transports for USB ADB or Links for Wi-Fi Direct and hotspot setup. Hardware and peer capabilities control which actions appear. Ethernet-only Waydroid does not offer hotspot or Wi-Fi Direct setup. Root and Shizuku can automate parts of a manual wireless setup. Route verification and fallback work the same way in Standard mode.',
                      ),
                      (
                        'Terminal and Files',
                        'Saved SSH devices open named windows in the main Termux workspace and share its font and keyboard. A paired device with its own tmux workspace opens straight into it, without a second local tmux around it, so tmux keys need the prefix once; Home’s Quick terminals returns to a terminal that is already open. The Android SSH server uses the app user’s initialized Termux shell and Home. Use termux as the SSH username, for example ssh termux@termux when that is the node’s hostname. Host keys and the target’s Tailscale SSH or OpenSSH access policy still apply. Open Termux on the receiving Android device first if its shell runtime needs setup. Standard, Shizuku and Root use the same unprivileged SSH session and have the same efficiency. Files opens the paired device’s Home when its file permissions allow it.',
                      ),
                      (
                        'Port forwarding from chats',
                        'A localhost link that an agent prints on another device (a dev server on the laptop, say) opens in Covey’s browser through covey-core port-forward PEER PORT: a local port on this device carries the connection over the paired Agent SSH link, on whatever route it uses. The receiving device forwards only to its own loopback ports and needs Terminal and commands allowed for this device. Standard, Shizuku and Root work the same way with the same efficiency.',
                      ),
                      (
                        'Agents know who operates their chat',
                        'An agent chat records which Covey last sent it a message: the device it runs on, or a '
                            'paired device. Once the Agent Hub is active on the device that runs the chat, the agent '
                            'is told when that changes, in a short note that only it sees. In the chat, covey operator '
                            'names the device, covey operator open URL shows a page in that device’s chat browser '
                            '(a localhost address there is forwarded as above; on Linux it opens the desktop browser, '
                            'and the agent is told when that fails), '
                            'and covey operator ring MESSAGE alerts the owner there with its normal notification sound '
                            '(ring with --mode ring, buzz with --mode vibrate). Ringing a paired device needs its Send '
                            'text permission for the device running the agent. Only the agent’s own device can ask; '
                            'paired devices cannot. Standard, Shizuku and Root work the same way.',
                      ),
                      (
                        'SSH names',
                        'ssh NAME, ssh NAME.covey and covey ssh NAME reach a paired device through Covey without Tailscale or DNS, over whichever route the device allows (direct LAN, hotspot, USB, WireGuard or covey-relay). Set this device’s own name under Networks → Services → SSH; paired devices learn it when they next reach it. A name set on this computer for another device (its device details) is used only until that device sets its own. Names default to the device name (vivo-v50). Two devices with the same name are reached by neither, and Covey warns at start. On Linux, Covey keeps an Include at the top of ~/.ssh/config (switch it off in the SSH card): NAME.covey always goes through Covey, and a plain NAME does only when nothing else resolves it, so Tailscale MagicDNS names keep their usual route. The proxy reaches only the paired device’s pinned identity; the receiving device still has to allow Terminal and commands. Any SSH user name is accepted (termux@ as usual). Root, Shizuku and Standard behave the same.',
                      ),
                      (
                        'Linux terminals in tmux',
                        'On Linux, opening a terminal (this computer or a paired or saved device) adds a window to your own tmux on its default socket: in the session an attached tmux client shows, else your most recent session, else a new one started as plain tmux would. When no client is attached, Covey starts a terminal window attached to that session (\$TERMINAL, xdg-terminal-exec or the first terminal found; choose one under Settings → Desktop). Without tmux, or with the setting off, terminals open inside Covey. Turn the setting off to open terminals inside Covey instead.',
                      ),
                      (
                        'Browser pane',
                        'Android: the globe button in the Workspace opens a web page above this phone’s terminal, with no address bar. It belongs to local tabs: on a paired device’s tab the button goes away and the pane steps aside with its page still running, and it returns on a local tab. The slim bar between them drags to any height and has Hide, Split and Large presets; Hide keeps the page loaded and running behind the terminal. Tap the title to enter an address or search, and use the menu to copy the address, open it in Chrome, switch Desktop site (a desktop Chrome user agent, on by default) or close it. Sign-ins persist in its cookies. Agent control (off by default) opens Chrome DevTools Protocol on 127.0.0.1:9222 whenever Covey runs, so Playwright, Puppeteer or MCP tools in Covey’s Termux can drive it (curl http://127.0.0.1:9222/json/version). The pane need not be open: an agent’s first connection starts the page at screen size, a dot on the globe button shows it is running, and opening the pane shows what the agent is doing. Hiding the pane keeps the page; Close ends it, and turning agent control off ends a page no pane shows. Loopback ports are open to every app, so Covey accepts only connections its own Termux opened (checked by UID) and refuses the rest. Web page fields type with Covey keys: while they are on, a field you tap or focus is marked inputmode="none" and virtualkeyboardpolicy="manual" so Android’s keyboard stays down, and the page’s own values return when you switch to the system keyboard in Covey keyboard settings. Browser resolution renders the page at 1280×720, 1920×1080 or 1080×1920 scaled into the pane. Fullscreen, Fullscreen portrait and Fullscreen landscape fill the screen at its own resolution and keep Android’s status bar. The eye button on the bar auto-hides it in the split pane and in fullscreen, leaving only the page; the small see-through eye (drag it anywhere) brings the bar back for a few seconds. Standard, Shizuku and Root work the same way; neither adds speed or battery savings here.',
                      ),
                      (
                        'Transfer permission',
                        'Connection preferences controls file transfers over internet, relay and mobile routes for this device. Route discovery and authentication work separately.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Quick Share and registered Sync',
                    badges: const [],
                    summary: 'Quick Share sends a draft once. Folder sync is managed in Files with a packaged engine on Android and Linux. Use a folder’s Sync action; Files → Synced folders manages registered pairs. Termux and tool commands are optional. Full pull stays a separate one-time copy.',
                    rows: const [
                      (
                        'Quick Share',
                        'Use the system picker to send a file or folder. Each peer controls incoming text and files separately. Save verified Android inbox items through the document picker.',
                      ),
                      (
                        'Full folder mode',
                        'Opt-in mirror of the real folder: hidden files, .git history, tracked and uncommitted work all sync. Review the folder first — secrets and caches are included. The manifest still skips Syncthing control files.',
                      ),
                      (
                        'Non-git modes',
                        'Untracked & ignored only stages approved persistent files and keeps the signed single-writer project handoff. All working files except .git stages every working file (including uncommitted and hidden) without Git metadata and without a clean-worktree gate.',
                      ),
                      (
                        'Full pull',
                        'A pair’s menu offers Full pull from either remote endpoint to this device; the destination is explicitly this device. It copies the actual folder including uncommitted files and .git by default, independent of its sync filter. Native verified streaming needs neither rsync, Syncthing nor Termux and leaves registrations and revisions alone.',
                      ),
                      (
                        'Phone storage, permissions and efficiency',
                        'Native phone storage with All Files Access and app Downloads use the same app-managed engine in Standard, Shizuku and Root modes. Root and Shizuku add no speed advantage for these accessible folders. The native engine runs as the Android app user or the Linux state owner. Linux Files uses the signed-in user’s Home, Downloads and filesystem permissions.',
                      ),
                      (
                        'Phone as controller',
                        'Choose any two paired machines or permitted phone folders. If neither folder is on the phone, it sends setup and status messages while file bytes flow between the endpoints. The Connection row opens the paired device’s Connections view. Choose a verified route in Overview or set up a radio in the device’s Connections tab, then return. Approve and sync now maps the selected connection onto the two folders’ networks and probes reachability. A dedicated link such as Wi-Fi Direct is usually fastest. The phone never silently relays files.',
                      ),
                      (
                        'Exclusions and symlink safety',
                        'The Exclude folders field lists relative subtrees (one per line or comma-separated) to leave out of both the verified manifest and the engine transfer, for example regenerable build artifacts such as flutter/ephemeral/.plugin_symlinks. Excluding a directory skips its whole subtree. Symlinks and special files in the folders that remain in scope are still blocked, and the error names the offending path. A managed .stignore mirrors the exclusions during the session; any foreign .stignore still fails closed.',
                      ),
                      (
                        'Approval, badges and network binding',
                        'Registered folders show a sync badge even while paused. Enable each paired controller in Files → Synced folders on the endpoint, or through Flutter SSH setup for a headless machine. Remote routes need no separate approval. Android endpoint-local socket adapters keep encrypted engine streams on the selected Network without a VPN or root; these are not controller relays. No idle background synchronization starts automatically.',
                      ),
                      (
                        'Projects',
                        'The legacy untracked/ignored project workflow retains signed single-writer revisions and matching clean Git branch/HEAD gates. Ordinary full-folder and working-file modes use the file-manager GUI and do not require Git or a Termux session. Working imports preserve Git, keep recovery copies and refuse concurrent local changes.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'ADB over USB (Wired)',
                    badges: const [
                      ('Most Battery Friendly', true),
                      ('Lowest Overhead & Latency', true),
                    ],
                    summary: 'Best choice whenever a USB cable is plugged in. Wireless ADB is ignored because it shares the Wi-Fi radio.',
                    rows: const [
                      (
                        'Why it is most efficient',
                        'Zero Wi-Fi beacon TX/RX, zero mDNS multicast wakeups, shielded wired USB transfer, and phone stays powered/charging via USB.',
                      ),
                      (
                        'Strategy',
                        'Detects wired USB serial only (adbEnabled && usbConnected && usbAdb) and configures adb reverse tcp:18731 tcp:8731 cleanly.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Wi-Fi (Existing Router / LAN)',
                    badges: const [
                      ('Best Everyday Balance', true),
                      ('Low Battery · High Speed', false),
                    ],
                    summary: 'Best wireless option when phone and laptop share a router (especially 5 GHz Wi-Fi 5/6).',
                    rows: const [
                      (
                        'Why it saves battery vs Hotspot',
                        'Reuses your existing wlan0 association in Wi-Fi power-save mode instead of running an AP/P2P beacon transmitter on the phone.',
                      ),
                      (
                        'Strategy',
                        'Laptop agent runs --lan-cidr auto (re-binding within ~2.5s on subnet switches). Foreground mDNS multicast lock pauses automatically when the app leaves foreground.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Wi-Fi Direct (P2P GO) & Wi-Fi Hotspot (Local AP)',
                    badges: const [
                      ('Fastest Off-Router Wireless', true),
                      ('Higher Battery Draw While Hosting', false),
                    ],
                    summary: 'Ideal when no router exists or router Wi-Fi is slow/isolated; targets 5 GHz (80 MHz / Wi-Fi 6 when hardware supports it).',
                    rows: const [
                      (
                        'Battery note',
                        'Hosting p2p-p2p0-* or ap0 keeps the phone Wi-Fi radio transmitting beacons continuously. Always tap Stop when finished so Covey restores wlan0.',
                      ),
                      (
                        'Strategy',
                        'Uses Root, Shizuku, or the Standard API to start the link. Covey normally tells the peer what to join first. When Android can keep router Wi-Fi while hosting a hotspot, it starts the hotspot first and sends the credentials Android actually chose.',
                      ),
                      (
                        'Linux and router Wi-Fi',
                        'A supported Linux laptop hosts Wi-Fi Direct on a separate interface and keeps its router Wi-Fi. The temporary interface gets its own MAC address if the driver copies the router interface address. The Linux agent needs network administration, wpa_supplicant and dnsmasq. When the phone hosts, the laptop joins by SSID on its regular Wi-Fi interface and returns to its previous network when you tap Stop.',
                      ),
                      (
                        'Overview transport picker',
                        'An open Wi-Fi Direct or hotspot link hides Tailscale. After you tap Stop, reachable Tailscale routes return to the Overview picker.',
                      ),
                      (
                        'After an app restart',
                        'Android keeps the last direct link for its paired device. Reconnect joins a laptop-hosted link that is still open and verifies the paired device. Restart recreates a phone-hosted link when Android released it. Standard mode can show the system Wi-Fi confirmation. Stop forgets the saved link.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Direct Link Channels, Width (80 vs 160 MHz) & Regulatory Domains',
                    badges: const [
                      ('Auto (Highest · Ch 161)', true),
                      ('Manual Channel & Width', false),
                    ],
                    summary: 'Control exact operating channel and channel width on Wi-Fi Direct and Hotspot to avoid congested lower channels or 20/40 MHz fallbacks.',
                    rows: const [
                      (
                        'Why Ch 161 (5805 MHz) & 80 MHz',
                        'UNII-3 spans 5735–5835 MHz (channels 149, 153, 157, 161 = one 80 MHz block; Ch 165 / 5825 MHz is 20 MHz only). Auto (Highest) picks Ch 161 on UNII-3 first for clean 80 MHz speed instead of congested Ch 36/149.',
                      ),
                      (
                        'Why 160 MHz is unavailable on UNII-3 / some pairs',
                        'Contiguous 160 MHz requires UNII-1+2 (Ch 36–64) or UNII-2e (Ch 100–128) AND 160 MHz hardware support on BOTH phone and laptop. If your laptop Wi-Fi card tops out at 80 MHz (VHT80/HE80), links negotiate 80 MHz.',
                      ),
                      (
                        'Linux 5 GHz & "sudo iw reg set US"',
                        'Some regulatory domains (e.g. country PK) disable Ch 36–144 in "iw list" and only enable Ch 149–165. When Setup via SSH installs the system systemd unit (covey-agent.service with CAP_NET_ADMIN), the laptop daemon automatically runs "iw reg set US" on the fly whenever mobile requests a locked 5 GHz channel.',
                      ),
                      (
                        'Privilege tier difference',
                        'Root & Shizuku pass exact width (-w 160 → -w 80) and frequency (-f) to "cmd wifi start-lohs" and "cmd wifip2p create-group-with-config". Standard mode passes custom frequency on Wi-Fi Direct via WifiP2pConfig.setGroupOperatingFrequency (Android 10+), while OS LocalOnlyHotspot picks its own channel.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'WireGuard',
                    badges: const [
                      ('Most Battery Friendly Tunnel', true),
                      ('Stateless UDP Crypto', false),
                    ],
                    summary: 'App-scoped WireGuard tunnel (.conf import strips default routes so system traffic never hijacks battery/data). Install it from Settings → Add-ons.',
                    rows: const [
                      (
                        'Why it is battery friendly',
                        'Stateless UDP Noise handshake with silent idle periods and lower userspace wakeups than persistent control-plane overlays; prefers direct LAN endpoints before external server hops.',
                      ),
                      (
                        'Strategy',
                        'Runs userspace wireguard-go/netstack (non-root Android & fallback) or kernel WireGuard module on Linux/rooted hosts.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Tailscale (App-Private tsnet / System tailscaled)',
                    badges: const [
                      ('Best NAT Traversal & Anywhere Access', true),
                      ('Direct UDP Preferred Over DERP', false),
                    ],
                    summary: 'Reaches peers across CGNAT/firewalls without root or VpnService on Android (uses system tailscaled on Linux). Install it from Settings → Add-ons.',
                    rows: const [
                      (
                        'Efficiency',
                        'Starts app-private tsnet only while visible/transferring (120s grace). Prefers direct UDP peer-to-peer (even using dual-interface rule 20000 on wlan0 during Hotspot); DERP relays increase latency and battery usage.',
                      ),
                      (
                        'Wi-Fi and mobile data',
                        'Uses Android’s default internet connection and reconnects when it changes. Signed-out nodes and unreachable peers stay out of the Overview transport picker. Root, Shizuku and Standard use the same tunnel with the same permissions and efficiency.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Covey relay (optional)',
                    badges: const [
                      ('Off by default: local-only', true),
                      ('Works on mobile data without Tailscale', false),
                    ],
                    summary: 'Your own relay servers join encrypted streams between your devices when no direct, Tailscale or WireGuard route works, for example a phone on mobile data and a laptop behind a home router. Without a relay Covey never uses the cloud. Install it from Settings → Add-ons.',
                    rows: const [
                      (
                        'Adding a relay',
                        'Networks → Transports → Covey relay → Manage relays: enter the relay’s domain or IP. Covey learns its name and owner from the relay. A relay can also be chosen when installing Covey on a computer over SSH, together with the device tag, or saved at install time with covey-core init NAME --relay HOST.',
                      ),
                      (
                        'Who can use it',
                        'The owner device signs which devices may use the relays; it sets each one in Manage relays or on the device’s Access card. Limited devices see and reach only the owner; trusted devices see and reach every device on the relays. A relay cannot read or change traffic: Covey’s own device-to-device TLS runs inside every stream, and each device still applies its ACL rules.',
                      ),
                      (
                        'Speed, battery and mobile data',
                        'Plain WebSocket over HTTP with a TLS fallback, so carriers treat it like web traffic and nothing is encrypted twice. Idle connections ping every 25 s; open sessions every 10 s so a dead mobile path is dropped within about 15 s. After two devices meet through a relay they exchange LAN addresses inside the encrypted stream and use the direct route when they share a network. Root, Shizuku and Standard use the same relay path with the same speed and battery cost.',
                      ),
                    ],
                  ),
                ],

                if (_showSection(
                  'app-updates',
                  'app updates github releases version apk install unknown apps permissions root shizuku standard upgrade peer binary ghost agent only headless background recents online battery notification wake on demand doze push fcm firebase keep awake offline wake lock reachable backup restore reinstall package move phone',
                )) ...[
                  _sectionHeader(
                    context,
                    Icons.system_update_outlined,
                    'Android App Updates',
                    'Check for updates in Settings or when the release app opens',
                  ),
                  _infoCard(
                    context,
                    title: 'Installing a GitHub release',
                    badges: const [],
                    summary:
                        'Covey asks before downloading. It selects a compatible APK '
                        'and verifies its XXH64, Android package, version and signing key.',
                    rows: const [
                      (
                        'Standard and Shizuku',
                        'Both use Android’s package installer. On first use, Android may ask '
                            'you to allow Covey to install unknown apps. Shizuku requires '
                            'the same steps and uses the same download and verification.',
                      ),
                      (
                        'Root',
                        'With Root mode enabled and UID 0 verified, Covey sends the APK '
                            'directly to Android’s package manager after you approve the download. '
                            'This saves installer taps. Download speed and battery use are the '
                            'same in all three modes.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Linux desktop: updates and the tray icon',
                    badges: const [('Linux', false)],
                    summary:
                        'The Linux app updates itself from the same GitHub releases '
                        'and can add a Covey icon to the panel for quick actions.',
                    rows: const [
                      (
                        'Updates',
                        'Covey checks when it opens and from Settings → Check for updates. '
                            'It downloads covey-linux-<arch>.tar.gz, checks its XXH64 against '
                            'CHECKSUMS.xxh64, unpacks it beside the installed folder and swaps '
                            'the two, keeping the old one as <folder>.previous. The agent '
                            'service binaries are replaced too and the service restarts. '
                            'Development builds and folders Covey cannot write are not changed.',
                      ),
                      (
                        'Tray icon',
                        'An add-on: Settings → Add-ons → Tray icon. Without it nothing runs in the panel or '
                            'starts at login. Each paired device has Send '
                            'files, Send clipboard, Browse files, Remote desktop and Terminal; '
                            'there are also Quick share, received texts to copy, agent '
                            'start/stop/restart and Settings. The icon turns red while a '
                            'pairing request waits. While it is on it starts at login and keeps running after '
                            'the window closes.',
                      ),
                      (
                        'Desktops',
                        'COSMIC and KDE Plasma show it as is. GNOME needs the "AppIndicator '
                            'and KStatusNotifierItem Support" extension '
                            '(gnome-shell-extension-appindicator); the add-on says when it is '
                            'missing. The icon uses the StatusNotifierItem protocol over D-Bus, '
                            'so no extra libraries are needed.',
                      ),
                      (
                        'Wayland',
                        'The window draws through XWayland when it is available: on '
                            'Wayland, Flutter\'s GTK view can freeze on its first resize '
                            '(seen on COSMIC with Mesa 26.3). Set COVEY_WAYLAND=1, or '
                            'GDK_BACKEND=wayland, to draw natively. Remote desktop, the '
                            'clipboard and the tray are not affected.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Versions and upgrades between devices',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Open a device in Devices: Software shows its app version and Go binary '
                        '(release · commit · build date · OS/arch) next to this device’s.',
                    rows: const [
                      (
                        'Phone to phone',
                        'If the other phone has a newer app, Update this device downloads its installed APK over the '
                            'paired mTLS link, checks XXH64 after writing it, then Android checks the package, a higher '
                            'version and the same signing key. If this phone is newer, Upgrade sends an offer; the other '
                            'phone shows it on Home and its owner installs it from there. Nothing installs without the '
                            'receiving owner’s choice.',
                      ),
                      (
                        'Linux agent',
                        'If a Linux device runs older agent binaries, Upgrade agent sends this app’s x86_64 build over the '
                            'connection you already have to it (direct or Covey relay, no SSH login needed), checks XXH64 on '
                            'that device and restarts its agent outside the session that installed it; Covey then waits '
                            'until the agent runs the new build. It needs Terminal and commands on that device, which '
                            'already allows the same commands. With a saved SSH login, Over SSH instead reinstalls it there.',
                      ),
                      (
                        'Desktop app and ghost mode',
                        'The ⋯ menu on a Linux device installs or updates its desktop app from this computer’s own app '
                            '(from a Linux computer), switches it to ghost mode, or gives this device full access. Ghost mode '
                            'removes the desktop app, its launcher and panel icon and keeps only the agent, a normal '
                            'systemd user service the machine’s users can see; this device gets every access, so nothing '
                            'needs approving on that screen.',
                      ),
                      (
                        'Tiers',
                        'Root installs a pulled APK without the installer screen. Shizuku and Standard use Android’s '
                            'installer (one confirmation). Download speed and battery use are the same in all modes.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Protect from uninstall',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Opt-in', true),
                    ],
                    summary:
                        'Settings → Data → Protect from uninstall makes Covey a device admin with no policies, so Android '
                        'refuses to uninstall it, and with it Termux, its packages and your code, until you turn the switch off.',
                    rows: const [
                      (
                        'Tiers',
                        'Standard shows Android’s device-admin screen once. Shizuku and Root turn it on directly with '
                            'dpm set-active-admin. Turning it off needs no privileges: the switch, or Android Settings → Security → '
                            'Device admin apps. The protection itself is identical in '
                            'every tier and costs no battery.',
                      ),
                      (
                        'Keep data on uninstall',
                        'On Android 10 and later the uninstall dialog also offers to keep Covey’s data, so a reinstall finds '
                            'Termux and your settings again. Backups (below) remain the safe way to move.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Covey feedback',
                    badges: const [
                      ('Android & Linux', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'Settings → Diagnostics → Covey feedback keeps the problems and ideas you or an agent wrote down '
                        'about Covey. It needs no add-on, and nothing is sent anywhere.',
                    rows: const [
                      (
                        'In a terminal',
                        'covey feedback lists them; covey feedback add bug "TITLE" adds one, with details from '
                            'standard input; done, reopen and delete take its number.',
                      ),
                      (
                        'With the Agents add-on',
                        'Agents → Covey feedback also shows paired devices’ lists, and typing @ in a Covey project '
                            'chat mentions an entry. Agents can write entries there too.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Developer mode',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Off by default', true),
                    ],
                    summary:
                        'Settings → Diagnostics → Developer mode lets this device’s Termux and paired devices with Terminal and '
                        'commands read Covey’s logs and errors and drive its screens, in release builds too: covey dev status, '
                        'logs, errors, tree, tap, text, scroll, back, screenshot.',
                    rows: const [
                      (
                        'How it works',
                        'The app serves a private socket in its state folder that only Covey’s own user (its Termux included) can '
                            'open. It reads the screen through the accessibility (semantics) tree and taps with synthetic touches, '
                            'so it needs no debug build and no driver extension. Paired devices go through the agent, which '
                            'refuses them unless they have Terminal and commands. Logs come from logcat, which shows the app, its '
                            'agent and Termux.',
                      ),
                      (
                        'Limits',
                        'The app must be open (its screen may be off). Hot reload needs a debug build. The terminal browser’s '
                            'web page is not in screenshots. The accessibility tree costs a little CPU, so turn Developer mode off '
                            'when you are done. It works the same in every tier.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Local ADB (flutter run on this phone)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Off by default', true),
                    ],
                    summary:
                        'Settings → Local ADB keeps Android’s adb daemon on 127.0.0.1:5555 for Covey’s own Termux, so adb devices '
                        'and flutter run work on the phone itself, also after Wi-Fi drops and, once set up, after a reboot without '
                        'opening Wireless debugging. It works like Shizuku’s start on boot and uses Termux’s adb (android-tools, '
                        'installed when you turn it on), so the terminal shares its key and server. Terminal has to be set up first: '
                        'until then the card only offers that.',
                    rows: const [
                      (
                        'Pairing (once)',
                        'Tap Pair with a code, open Wireless debugging → Pair device with pairing code, and type the code into '
                            'Covey’s notification. Covey finds the pairing port over mDNS and runs adb pair. Android keeps the key '
                            'until you revoke debugging authorizations. If adbd already listens on 5555 (an earlier adb tcpip), '
                            'no pairing is needed: Covey asks for no code, only Android’s own Allow USB debugging prompt appears. '
                            'Tap Always allow there.',
                      ),
                      (
                        'Each boot',
                        'Covey turns Wireless debugging on, finds its random port over mDNS, connects and runs adb tcpip 5555, then '
                            'turns Wireless debugging off again if it turned it on. adb lists the phone as emulator-5554 (adb finds '
                            'port 5555 itself) or 127.0.0.1:5555. Turning Local ADB off puts adbd back on USB only if Covey '
                            'switched it to TCP (a computer’s adb tcpip keeps working), and turns USB debugging off again if '
                            'Covey turned it on.',
                      ),
                      (
                        'Standard',
                        'Turning Wireless debugging on from an app needs WRITE_SECURE_SETTINGS. Covey grants it to itself over its '
                            'first adb connection (pm grant), so only the first setup needs the Settings screen. A computer can grant it '
                            'once instead: adb shell pm grant com.termux android.permission.WRITE_SECURE_SETTINGS (Settings → Local ADB → '
                            'Start after reboot copies the command). The grant survives reboots and app updates.',
                      ),
                      (
                        'Shizuku',
                        'Covey grants WRITE_SECURE_SETTINGS through Shizuku at once, so even the first connection turns Wireless '
                            'debugging on by itself. Pairing still needs the pairing code, because only Settings shows it. '
                            'After a reboot, once Local ADB is connected, Covey starts an installed Shizuku that is not running '
                            '(adb shell …/libshizuku.so, as Shizuku\'s own guide does), so Shizuku features come back without a computer. '
                            'shudo and adb devices in Termux work over Local ADB as well.',
                      ),
                      (
                        'Root',
                        'Root grants the permission the same way. The opt-in Root feature Local ADB without Wi-Fi starts adbd on '
                            '127.0.0.1:5555 with runtime properties (service.adb.tcp.port, ctl.restart adbd) after a reboot, so no '
                            'Wi-Fi is needed. Nothing persistent is changed. Restarting adbd drops other adb sessions, such as USB.',
                      ),
                      (
                        'Limits and cost',
                        'Wireless debugging needs Wi-Fi: a boot on mobile data, or a phone that hosts the hotspot instead of joining '
                            'Wi-Fi, waits for Wi-Fi (except with the Root feature). '
                            'Android may ask once per network to allow wireless debugging (Always allow). Port 5555 listens on every '
                            'interface, but adbd still accepts only trusted keys. Covey does this once per boot and when you tap '
                            'Connect now; nothing runs in between, so there is no battery cost. Some banking apps refuse to run '
                            'while USB debugging is on.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Backing up and moving Covey',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Encrypted', true),
                    ],
                    summary:
                        'Settings → Back up Covey data saves one encrypted file; Restore Covey data brings it back '
                        'after a reinstall, a new phone, or the move to the com.termux package.',
                    rows: const [
                      (
                        'What it holds',
                        'This device’s identity and pairings, access rules, SSH logins, settings, theme, the vault list '
                            'and password vaults, HTTP/FTP shares, sync setup, and app Tailscale/WireGuard state. '
                            'Optionally received files (downloads, Quick Share inbox, Recycle Bin). Termux Home has its own '
                            'backup (Termux settings); vaults in shared storage stay where they are.',
                      ),
                      (
                        'Safety',
                        'scrypt and AES-256-GCM in authenticated 1 MiB chunks; a wrong passphrase, a damaged or a '
                            'truncated file is refused before anything changes. The saved file is read back and checked '
                            'with XXH64. Restore verifies everything in a staging folder, stops the agent, Tailscale and '
                            'WireGuard, keeps the replaced data in a .pre-restore folder, then restarts Covey.',
                      ),
                      (
                        'New package or reinstall',
                        'Paths inside the old app folder (for example /data/user/0/com.example.old) are '
                            'rewritten to the new one in settings, the database, and Termux Home text files and links. '
                            'A backup from another device asks first: restoring it gives this device that identity, so '
                            'retire the old device. Root and Shizuku grants, accessibility, battery '
                            'exemption and folder access granted through Android’s picker must be granted again.',
                      ),
                      (
                        'Recommended order',
                        'Between Covey installs: '
                            '1. Back up Covey data and Termux Home. 2. Uninstall, then restart the phone '
                            '(on some phones the old agent keeps running and holds port 8731 until a restart; with Root, '
                            'Covey stops it itself). 3. Install the new app and open it once. 4. Restore Covey data '
                            '(Covey restarts). 5. Restore Termux Home from Termux settings.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Staying online in the background',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Networks → Services → Covey agent → Stay online in the background (on by default) keeps the agent, Agent SSH, '
                        'app Tailscale and WireGuard running after Covey leaves the screen or is removed from Recents.',
                    rows: const [
                      (
                        'How it works',
                        'A foreground service with a silent notification keeps the process alive; it is not stopped '
                            'with the task and Android restarts it if it is killed. It also starts by itself after the phone '
                            'restarts and after Covey is updated, so the phone is reachable without opening Covey. '
                            'Go offline in the notification, or turn '
                            'the setting off, to stop it. Without it, Covey goes offline shortly after it leaves the screen.',
                      ),
                      (
                        'On mobile data',
                        'With no local network, the local agent still serves Agents and owned-seat limits. '
                            'It keeps running for your Covey relay, Tailscale and WireGuard, '
                            'so paired devices still reach the phone through the relay. If the agent stops on its own, '
                            'for example when the phone’s power manager ends it, Covey starts it again after a few seconds, '
                            'waiting up to a minute between attempts. This works the same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Battery',
                        'Idle connections cost little: the agent waits on sockets, and LAN discovery (the multicast lock) '
                            'still runs only while the app is visible. Some phones stop background apps anyway; Settings → '
                            'Unrestricted battery use opens Android’s own exemption dialog. Without it, a relay wake '
                            'gives Covey only a few seconds of network before Doze cuts it again, so the phone drops '
                            'off the relay and other devices see it as unreachable. Standard needs that one tap; with '
                            'Root or Shizuku, Covey adds itself to the same allowlist (deviceidle) on its own, with the '
                            'same battery cost as the tap.',
                      ),
                      (
                        'Nothing streams to a hidden screen',
                        'Terminal and Remote desktop send nothing to the screen while you cannot see '
                            'them. Terminal output waits in memory (about 1 MB per session, oldest dropped first) while '
                            'another tab is open or Covey is in the background, and appears when you return; shells and SSH '
                            'sessions keep running, and bells still ring. A remote desktop viewer pauses the host, which '
                            'stops sending picture, sound and pointer and resumes at a fresh keyframe. Notifications are unaffected. The same '
                            'on Standard, Shizuku and Root.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root behave identically: the foreground service and Android’s battery '
                            'exemption dialog need no privilege, so Root or Shizuku would add nothing here.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Wake on demand',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Networks → Relays → Wake on demand closes this phone’s relay connections after 5 minutes '
                        'without use. When a paired device connects through the relay, the relay sends a push '
                        'through Firebase Cloud Messaging so the phone can reconnect.',
                    rows: const [
                      (
                        'When a device wakes',
                        'Home and Devices check LAN (and online relay presence on refresh) without sending a push, so a phone open in the foreground shows its live route and battery while a closed idle phone shows Sleeping or offline with its last handshake. '
                            'Tap Connect on the device to wake a sleeping phone through the relay if needed. '
                            'A device with a manually selected transport uses that transport.',
                      ),
                      (
                        'Why',
                        'An open relay connection is pinged every 25 s so carrier NAT keeps it alive, and each ping '
                            'wakes the mobile radio. While dozing the phone sends nothing over the internet.',
                      ),
                      (
                        'What stays',
                        'When Covey is closed on Android with internet and an FCM push token registered with '
                            'covey-relay, and no terminal tab, file transfer, SOCKS5 proxy, remote desktop or active '
                            'agent session/chat is running, Covey stops its foreground service and clears the '
                            'persistent notification so Android can put the app into deep Doze. Paired devices wake '
                            'it on demand via high-priority FCM push. Without usable push, the phone stays idle unless '
                            'you turned on Stay reachable offline. Standard, Shizuku and Root behave identically here.',
                      ),
                      (
                        'Unified gateway wake & activity holds',
                        'Covey’s Unified Network Gateway detects when a paired phone has gone to sleep during file browsing, video streaming, transfers, terminal sessions or agent chats, wakes it in the background through the relay (and upgrades back to direct LAN once reachable), and continues the request transparently. '
                            'While active features run, the phone extends its awake hold automatically: 10 minutes after file-manager browsing, and 15 minutes after video/audio range reads, terminal/SSH sessions, or agent chats. Passive status checks do not extend wake time so idle devices return to deep Doze promptly. '
                            'Standard, Shizuku and Root achieve identical wake reliability, speed and battery efficiency here.',
                      ),
                      (
                        'Staying awake for work',
                        'While Wake on demand has the phone awake, Covey holds a CPU wake lock, so Doze cannot freeze '
                            'a transfer, buffered video stream or session half-way. The lock ends when the activity hold and idle window finish.',
                      ),
                      (
                        'What the push carries',
                        'Only a wake flag and a random number: no names, addresses or messages. The relay sends it '
                            'only for a device the owner allowed to reach this phone, at most once per 30 s per device '
                            'and 200 times a day. Removing a device from the relay forgets this phone’s push token there.',
                      ),
                      (
                        'Needs',
                        'Google Play services and a relay with a push gateway (the switch appears only then). '
                            'The app takes Firebase settings from the relay. If push is unavailable and the LAN fallback is off, '
                            'open Covey on the phone to make it reachable.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root use the same Android background service and have the same '
                            'reconnect speed and battery cost. A received push briefly holds a CPU wake lock while '
                            'the relay connects, with a 30-second timeout. Phones whose power manager blocks apps '
                            'can still miss a push. On HyperOS, Covey needs Autostart.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Stay reachable offline',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Stay reachable offline in Home\'s More menu (⋮; a switch with what it is doing now) keeps the phone awake for the local network when no network '
                        'has working internet, for example on a hotspot or Wi-Fi without internet. Without '
                        'internet no push can wake the phone, so this is the only way to stay reachable there.',
                    rows: const [
                      (
                        'With internet',
                        'The switch does nothing: the phone dozes, and the app, a push or a connection wakes it '
                            '(Wake on demand). After 5 idle minutes it dozes again.',
                      ),
                      (
                        'Without internet',
                        'Covey holds a CPU wake lock while it has a local link to listen on (joined Wi-Fi, Ethernet, '
                            'hotspot or USB tethering). The lock ends as soon as internet returns or the link goes away.',
                      ),
                      (
                        'Battery',
                        'A held CPU costs more than Doze; how much depends on the phone. Leave the switch off if '
                            'nothing on the local network needs this phone while it has no internet.',
                      ),
                      (
                        'Needs',
                        'Stay online in the background on, and Unrestricted battery use. Android honours the wake '
                            'lock in Doze because the background service runs in the foreground. On Vivo/iQOO also '
                            'allow high background power use and Autostart in i Manager; the maker power manager '
                            'can otherwise stop the service.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root behave identically: the wake lock and the battery exemption '
                            'need no privilege, so Root or Shizuku add no efficiency or speed here.',
                      ),
                    ],
                  ),
                ],

                if (_showSection(
                  'files',
                  'file manager storage permissions password short link apk internal termux home termux-open xdg-open termux-open-url open with installer content provider receive send to phone recycle bin delete drag drop manage_external_storage all files xxh64 http ftp share qr link unpaired vault cryptomator encrypt passphrase cloud grid gallery photo video audio pdf viewer move rename select multiselect zip tar archive extract compress',
                )) ...[
                  _sectionHeader(
                    context,
                    Icons.folder_outlined,
                    'File Manager Permissions & Storage Strategy',
                    'Verified with XXH64 (xxhsum -H1), atomic no-overwrite staging, and symlink safety',
                  ),
                  _infoCard(
                    context,
                    title: 'Termux Home (Built-in Terminal)',
                    badges: const [
                      ('Zero Permissions Needed', true),
                      ('Fastest Local I/O', false),
                    ],
                    summary: 'Always available in Termux’s own app-private home, /data/data/com.termux/files/home, with zero Android dialogs or SAF overhead.',
                    rows: const [
                      (
                        'Why Covey installs as com.termux',
                        'Every Termux package is compiled for /data/data/com.termux: programs find their libraries, '
                            'configuration and scripts there. Under its own package name Covey had to steer them with '
                            'library paths and a path-translation shim, and Android’s own programs (am, pm, cmd) could '
                            'break when those settings reached them. As com.termux the paths are real, so packages from the '
                            'official Termux repositories run unmodified, the same in Standard, Shizuku and Root. The shell '
                            'environment matches the Termux app: no LD_LIBRARY_PATH, and Termux’s termux-exec preloaded. '
                            'Covey replaces the official Termux app: both cannot be installed together, and Termux add-ons '
                            '(Termux:API, Termux:Widget) do not work because they must be signed with the Termux key. '
                            'Moving from the old com.afzaltahir.covey app: back up Covey data and Termux Home, install the new '
                            'app, restore both, then uninstall the old app.',
                      ),
                      (
                        'Strategy',
                        'Direct POSIX file/tar streaming with atomic staging and XXH64 target verification before publishing.',
                      ),
                      (
                        'Switch between Termux and Files',
                        'Files opens the current tmux pane’s folder on the left; on a paired device’s tab, the folder of the pane this phone shows there (its tmux client is marked with COVEY_WORKSPACE_PEER). The storage pickers list each distinct pane folder, shortened from the start so the last folder always shows. '
                            'Open in Termux in a local folder’s menu creates a tmux window there. '
                            'Standard, Shizuku and Root use the same app-owned tmux and file APIs, with identical I/O and battery use. '
                            'Internal storage uses the existing storage grant. Paths outside Files storage appear as unavailable shortcuts. '
                            'For paired devices, an updated Covey agent with tmux and Agent SSH enabled opens a remote workspace: '
                            'the tmux already running on that device (the session used last), or a new default session when none runs '
                            '(0 on Linux, started outside the agent service so restarting the agent never ends it; main on Android). '
                            'The left pane shows its shared folder and the right pane is local. The remote owner must allow '
                            'Terminal and commands plus browse access to the folder. The feature uses the same grants in every Android tier.',
                      ),
                      (
                        'Dropped connections reconnect',
                        'A paired-device terminal that loses its connection (Wi-Fi change, doze, relay restart) '
                            'reconnects by itself, waiting 2 s, then up to a minute between attempts, and attaches '
                            'the same tmux session again, so programs keep running on the far side. It retries '
                            'only a connection that had worked, and pauses after about 40 attempts until you press '
                            'Enter. Ctrl-C stops it. Saved SSH hosts with a password close instead. The same on '
                            'Standard, Shizuku and Root.',
                      ),
                      (
                        'Off the relay once a direct route answers',
                        'A terminal or agent chat that had to start on the Covey relay (the other device had not '
                            'joined the hotspot yet, say) checks for a direct route after 8 s, then less often, up to '
                            'once a minute. Once one answers, a terminal tab ends its relay stream and reconnects '
                            'straight into the same tmux workspace, and the chat proxy drops its relay connections so '
                            'the chat continues direct. Each check is one TLS handshake on the current LAN, nothing '
                            'over the relay or mobile data. Files already switches to the LAN on its own. A shell '
                            'without the tmux workspace stays on the relay, since a reconnect would end it. The '
                            'same on Standard, Shizuku and Root.',
                      ),
                      (
                        'termux-open, xdg-open and termux-open-url',
                        'The Termux commands work unmodified: Covey answers them as com.termux.app.TermuxOpenReceiver, '
                            'like the Termux app. termux-open FILE (also xdg-open) hands a file to another app as a '
                            'content://com.termux.files link with a one-time read grant; --send shares it, --chooser '
                            'always asks which app, --content-type sets the type. An APK opens the system Package '
                            'Installer (Covey asks for Install unknown apps once); add --chooser to pick another app, such as an '
                            'archive viewer. URLs and termux-open-url open in the browser. Files must be under Termux’s '
                            'files folder or shared storage. Covey’s own Open with uses the same link. Other apps cannot '
                            'read Termux files unless one was opened for them. Android does not let an app open another app '
                            'while it is in the background, for example from an SSH session: Covey then posts a notification '
                            '(Tap to install or Tap to open) that does it when tapped, unless Display over other apps is allowed. '
                            'Standard, Shizuku and Root work the same: no privilege is involved, so Root or '
                            'Shizuku add nothing here.',
                      ),
                      (
                        'Receiving files into Termux Home',
                        'A paired device can copy or move files straight into this phone’s Termux Home when its '
                            'access card has More → Termux files and Files → Browse & download on. Transfers need a direct '
                            'local network connection. They are verified with XXH64, staged and never overwrite. Received '
                            'files belong to the Termux user. Executable bits are not kept, so run chmod +x on scripts. '
                            'This phone can also pull files from a paired device into Termux Home '
                            '(the Termux Home target). Quick Share files arrive in Covey’s inbox instead. '
                            'Standard, Shizuku and Root work the same: no privilege is involved.',
                      ),
                      (
                        'Settings → Back up Termux Home',
                        'Back up hidden files, projects, configs and installed package names. '
                            'Links are stored as links. Covey verifies the saved archive '
                            'and reports unreadable or disappearing entries. Restore validates '
                            'the archive before switching Homes, keeps the previous Home and '
                            'saves a package install command. Standard, Shizuku and Root use '
                            'the same file access, picker, and verification.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'All Files Access (MANAGE_EXTERNAL_STORAGE)',
                    badges: const [
                      ('Most Efficient Shared Storage', true),
                      ('Android 11+ Direct POSIX', false),
                    ],
                    summary: 'Recommended on Android for serving or copying large /storage/emulated/0 folders.',
                    rows: const [
                      (
                        'First-run & File manager handling',
                        'If Internal storage has not been granted yet, File manager displays an inline Grant storage access prompt (plus Open Termux Home fallback) instead of failing, and Root/Shizuku modes grant MANAGE_EXTERNAL_STORAGE automatically.',
                      ),
                      (
                        'Why it beats ContentProvider IPC',
                        'Reads and writes files directly via kernel syscalls instead of per-file ContentProvider Binder IPC round-trips, saving CPU and battery on large folder transfers.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Recycle Bin & Drag-and-Drop',
                    badges: const [
                      ('Recoverable Trash', true),
                      ('Verified Copy & Move', false),
                    ],
                    summary: 'Move local files or folders to the Recycle Bin to restore later, permanently delete them, or drag items onto the other panel or directly onto any folder to copy or move.',
                    rows: const [
                      (
                        'Safety',
                        'Recycle Bin uses atomic same-filesystem moves when possible and refuses to overwrite existing files on restore.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Voice typing and font presets',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('On-device when available', true),
                    ],
                    summary:
                        'Swipe up on the keyboard Enter key to dictate. The text appears in a panel for '
                        'review; Insert types it, Insert & Run also presses Enter. Tap Aa in the Termux bar to '
                        'cycle font size presets, or long-press it to pick one.',
                    rows: const [
                      (
                        'Speech engines',
                        'Android speech service (default): no download, live text while you speak; on Android 12+ with '
                            'an offline language installed it stays on the phone, falling back to the regular service if '
                            'the on-device one does not start. Parakeet on-device AI (NVIDIA Parakeet TDT 0.6B v3, '
                            'CC-BY-4.0): fully offline, 25 European languages detected automatically, a one-time 586 MiB '
                            'download verified with XXH64, about 1.2 GB of memory while transcribing; the text appears '
                            'after you tap Done and the model unloads after 5 idle minutes.',
                      ),
                      (
                        'Settings',
                        'Terminal settings → Font size presets (2–6 sizes, 8–28 pt). Covey keyboard settings '
                            '(the keyboard\'s gear key, or Settings → Keyboard) → Voice typing '
                            'language, Prefer on-device recognition, and Make Insert & Run the main button. '
                            'Enter ↑ and the other gestures can be remapped to Voice Typing or Cycle Font Size Preset.',
                      ),
                      (
                        'Tiers',
                        'Standard asks for the microphone permission the first time. Root and Shizuku grant it '
                            'automatically with the other runtime permissions. Speed, accuracy and battery use are the '
                            'same in every tier.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Agent chats (no terminal)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Long poll, no timers', true),
                    ],
                    summary:
                        'Open Agents to see Projects and chat with Claude Code, Codex, Antigravity, Qwen Code, Gemini CLI and '
                        'OpenCode on this device or a paired one, without a terminal. The Covey agent runs each '
                        'CLI in its own structured mode (Claude\'s stream-json control protocol, codex app-server, '
                        'ACP for the others), so nothing extra is installed and your own logins, settings and '
                        'sessions are used.',
                    rows: const [
                      (
                        'In a chat',
                        'Formatted replies, collapsible thoughts, tool steps with their diffs, the plan, and a '
                            'status with elapsed time. Permissions and questions appear above the message box: allow '
                            'once, for the chat, or deny; pick one or several options or type your own answer. In '
                            'attended mode a countdown shows when Covey picks the recommended answer; typing, '
                            'picking an option or tapping it stops it for good. The '
                            'row of buttons under the message (icons with a tooltip on a phone, named on a wide '
                            'window: model and effort, permissions, questions, loop, errors) change the model and '
                            'effort and the permission mode, up to YOLO (the agent\'s own '
                            'bypass mode, or Covey approving everything for agents without one). Stop interrupts the '
                            'reply; the agent\'s helpers and background shells go on. Stop everything in the menu ends them too, '
                            'after naming them.',
                      ),
                      (
                        'Background chats',
                        'An agent can ask another agent for a review or a part of the work in a chat of its own (the '
                            'background_chat tool of the Covey MCP). Such a chat is not in your chat list: the button '
                            'in the top bar of the chat that started it shows their number, coloured when one works or '
                            'waits for you, and lists them. Open one to read or write in it, keep it as a normal chat, '
                            'or delete it. It never gets wider permissions than the chat that started it. Unused ones '
                            'go after 7 days. Same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Restart Covey or covey-agent',
                        'Settings → Service & app lets you restart covey-agent (the background service), '
                            'restart the Covey window/app, or on Linux restart both together. On Linux, '
                            'restarting covey-agent runs covey-agent.service restart (also available from '
                            'Connections → Agent, the Linux tray menu, or `covey agent-service restart`). '
                            'On Android, Restart covey-agent restarts the background LAN/agent service without '
                            'closing the app, and Restart Covey relaunches the app. Same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Requests',
                        'What you asked for in a project, with its status: pending, in progress, needs you or done. '
                            'Agents add each request and keep it current through the Covey MCP, also those you send '
                            'while they work, and every chat of the project shares the list, so a handoff or a long '
                            'chat forgets nothing. It stands beside the chat on a wide window; on a phone the chip '
                            'under the chat\'s title opens it. One that needs you shows the agent\'s question: tap an answer or type your own, '
                            'and it goes to the agent. Tick, reopen or drop a request, or mention it in a '
                            'message (Mention in chat, or @ and its number or words) to have it checked again. '
                            'Below them, Answers keeps what agents replied to your plain questions asked while they '
                            'were already busy with other work, so those answers do not get lost in the chat (when idle, '
                            'agents answer directly in chat): tap one to read it, mention it as "answer #3" or remove it. '
                            'Same on Standard, Shizuku and Root.',
                      ),
                      (
                        'MCP servers',
                        'A chat starts with Covey\'s own MCP server only. The others in the Agent Hub start when an '
                            'agent uses them and end with the chat, which saves memory, battery and tokens. Context → '
                            'MCP & tools lists them: switch on those the project always needs, and the connectors of '
                            'your Claude account if you use them there. An agent can do the same itself. The add-on '
                            'Covey MCP also connects agents outside Covey, such as VS Code: its page has the entry '
                            'to copy and keys. Same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Auto-compact size',
                        'Tap the usage rings, then Auto-compact, and choose at what context size the conversation is '
                            'summarized: for this chat, or for every chat on its profile on that device (also in the '
                            'profile\'s options in Accounts & limits). Smaller saves usage; the smallest is 70k. '
                            'Without a choice the agent decides, usually near the model\'s limit.',
                      ),
                      (
                        'Limits',
                        'Usage limits shows each agent\'s 5-hour, weekly or monthly windows with the time to reset, '
                            'and a chat\'s header shows its sign-in\'s tightest window as a small ring (the percent '
                            'left; green, yellow under 30%, red under 10%; wide windows also name each window: 5h, wk, '
                            'mo). Tap it (or Usage and limits in the menu) for every window with its bar and reset '
                            'time and the chat\'s context, '
                            'from the agent itself (Claude\'s usage request, Codex rate limits, agy usage). A sign-in '
                            'that does not report limits says so. Only the device that runs the agents reads them: '
                            'while any device shows its limits (asked in the last 10 minutes) it reads every sign-in '
                            'once every two minutes and answers every device from that readout, so ten devices '
                            'watching cost one read and a quiet device reads nothing. A device showing them waits '
                            'for the next readout and updates the moment it lands; the time shown is when the owner '
                            'read them. Refresh on the owner itself reads again (at most every 30 seconds); refresh '
                            'from another device gets the shared readout. The same in Root, Shizuku and Standard.',
                      ),
                      (
                        'Device use',
                        'While a chat\'s message box is empty it shows the CPU, RAM and GPU use of the device the '
                            'chat runs on, which may be a paired device. That device\'s Covey agent reads it '
                            '(GET /v1/chat/system) and answers every viewer from one sample at most half a second '
                            'old, so several screens watching cost one read. A part it cannot read is left out; '
                            'it never shows a guessed figure. A Linux computer shows CPU (/proc/stat) and RAM '
                            '(/proc/meminfo) and GPU for AMD graphics (gpu_busy_percent) and Intel graphics: the '
                            'busiest engine from the i915 perf counters, the figure intel_gpu_top shows. Linux lets '
                            'only programs with CAP_PERFMON read those, so Covey ships a tiny helper that does this '
                            'one read and nothing else. While Monitoring or Agents is on it is installed as '
                            'state/bin/covey-gpu-pmu and gets that '
                            'capability when the update can do so without a password (root or passwordless sudo). '
                            'Otherwise run `covey-core gpu-access on --prompt` once; `gpu-access status` says how the '
                            'GPU is read and `gpu-access off` removes the helper. NVIDIA graphics publish no busy '
                            'figure a normal user may read. On Android, Standard shows '
                            'RAM only, because Android does not let apps read CPU time or GPU counters. Shizuku '
                            '(or Local ADB) adds CPU and, where the phone lets the shell user read its GPU counter, '
                            'GPU. Root adds CPU and GPU (MediaTek, Qualcomm and Mali counters) once Root access is '
                            'on in Settings; Covey never asks for root otherwise. Shizuku and Root keep one shell '
                            'open while someone looks, restart it every 30 seconds so a removed grant shows, and '
                            'close it after 15 quiet seconds, so they cost no battery when nobody watches.',
                      ),
                      (
                        'Resume',
                        'History lists the sessions each agent saved on that device, including ones started in a '
                            'terminal, and resumes one as a chat. A chat\'s menu copies the command that continues it '
                            'in a terminal; stop the chat first, because one session can have one live process. A '
                            'chat left alone for 20 minutes stops its agent and resumes it with the next message.',
                      ),
                      (
                        'Terminal chat screen',
                        '`covey agents` (or `covey ai`) in a terminal lists every chat by folder; Enter opens a '
                            'Covey chat on Covey\'s own chat screen in that terminal, through the same chat API as '
                            'the app, so attended and unattended, YOLO, loop, failover, queued messages, stuck '
                            'detection and the history on every device all apply. A saved session continues as a '
                            'Covey chat, and New chat starts one with the sign-in\'s last model, effort and '
                            'permissions. Replies show as text with headings, lists, code and bold; thoughts and '
                            'tool steps stay one line until you select them (↑ on an empty box, then Enter) or tap '
                            'them, and Ctrl+O shows every one in full. Scrolled up (PgUp, wheel or swipe) it holds '
                            'still and loads earlier messages; End follows again. Enter sends, Alt+Enter or '
                            'Shift+Enter adds a line, / completes slash commands, and messages typed while the '
                            'agent works are queued above the box, where Enter edits, sends now or removes them. A '
                            'question or permission shows numbered answers and its countdown; press the number or tap it. The live '
                            'line shows the verb, time, tokens and command, and the settings line the model, '
                            'effort, question mode, YOLO and context use (tap one to change it). Tab opens the '
                            'menu: model, effort, questions, permissions, then loop, failover, compact, rename and '
                            'Open in the agent\'s own CLI. Esc stops a working turn and goes back when idle; '
                            'Ctrl+D or Ctrl+C twice goes back too. `covey ai open CHAT --device NAME` opens a paired '
                            'device\'s chat. It fits 40 columns and takes taps and swipes in Termux.',
                      ),
                      (
                        'Other devices',
                        'The chat list shows this device\'s chats and those of every paired device this one follows '
                            '(its alerts on or paused), each row naming its device; Covey reaches them through '
                            'that device\'s agent over mTLS (direct first, then covey-relay), and that device must give '
                            'this one Terminal and commands, because its agents run commands there. The device chips '
                            'pick whose usage limits show (This device first) and where New chat starts; a device you '
                            'do not follow yet offers to show its chats here. Chats this device started or used on a '
                            'device it does not follow are listed too (only those). On a wide window the sidebar groups '
                            'chats by project folder (+ starts a chat in that folder); with no chat open the main pane '
                            'shows New chat with every agent and its sign-ins, ready to start (Ctrl+N opens it too), '
                            'and History, Agents (accounts and seats), alerts and the answer mode sit in the '
                            'sidebar\'s footer. Drag the line between the sidebar and the chat to resize it; Covey '
                            'keeps the width. The agent keeps the last list, usage limits and updates it read from '
                            'each device (STATE/cache/chat-snapshot.json), so the tab shows them the moment the app '
                            'opens and refreshes them behind; Home\'s Quick agent chats shows the newest three the same '
                            'way.',
                      ),
                      (
                        'Alerts',
                        'When a chat needs you or finishes and nobody is looking at it, the device running it '
                            'notifies (Android\'s Agent alerts channel, a Linux desktop notification). While you use '
                            'Covey on that device (window in front and touched in the last two minutes) only it is '
                            'told; otherwise every device that follows it gets the alert too (Agents → the devices '
                            'icon, Chats from devices), and the Agents tab offers "Notify this device" for each paired '
                            'device you do not follow yet. The device '
                            'that started a chat (or sent it a message in the last 30 days) gets that chat\'s alerts '
                            'without following, while it still has Terminal and commands there; pausing that device\'s '
                            'alerts stops them. The output always stays on the device that runs the chat; others read '
                            'it only while they show the chat. Each chat '
                            'keeps one notification. Its buttons answer a permission or question, Reply types an '
                            'answer, and on a finished or failed chat Continue sends the next message, so a chat '
                            'started on the laptop goes on from the phone. Tapping it opens that chat. Once the chat '
                            'is answered anywhere, its notification goes away on every device. Answering from '
                            'another device needs Terminal and commands for it, as chats do. The same in the Root, '
                            'Shizuku and Standard tiers: ordinary notifications and app-private files only.',
                      ),
                      (
                        'While it works',
                        'Messages sent while the agent works go into the running turn where the agent allows it '
                            '(Claude Code, Codex\'s turn/steer) and otherwise wait for the turn to end. Type / for the '
                            'agent\'s slash commands (Claude\'s and ACP agents\' own; /compact and /review for Codex). '
                            'Subagents and background tasks show inside their tool card with their state and summary; '
                            'a banner counts background tasks still running. Tapping a step (a command, a file, an '
                            'edit, a subagent) opens it in full without moving the chat: beside the chat on a wide '
                            'window (drag its edge to resize), in a sheet on a phone; its X (or Back) closes it, and a '
                            'subagent\'s steps open inside it with a back arrow. Long press a chat in the list for loop, '
                            'stop and remove.',
                      ),
                      (
                        'MCP servers',
                        'The book button in a wide chat\'s header (on phones: Instruction files or MCP servers and '
                            'tools in its menu) opens Context. Instructions lists the '
                            'files the agent reads for that folder, by its own rules, with their text: Claude Code\'s '
                            '~/.claude/CLAUDE.md, CLAUDE.md and AGENTS.md in the folder and every folder above it, and '
                            'files those name with @path; Codex\'s ~/.codex/AGENTS.md and AGENTS.md (or '
                            'AGENTS.override.md) from the repository root down; GEMINI.md or QWEN.md the same way. '
                            'MCP & tools lists the agent\'s MCP servers with their state; tap a server\'s tool count '
                            'for its tools. Claude Code '
                            'and Codex turn servers on or off through the running agent (Claude per folder, Codex in '
                            'its config.toml); Antigravity through agy mcp enable/disable; Qwen and Gemini only list '
                            'them. Server URLs and headers are never sent to the app.',
                      ),
                      (
                        'Attended and unattended',
                        'Questions follow the device\'s mode (Agents → settings; unattended until you choose), '
                            'which terminal agents read through the Covey MCP\'s session_status or `covey mode`, or the '
                            'chat\'s own choice. An old ~/.agent-mode is moved into the settings once (kept under '
                            '~/.afzl-covey/.rollback). Unattended answers a question at once with the recommended option and '
                            'tells the agent to record the decision; attended waits two minutes for you first. '
                            'Unattended also answers requests that an agent marks "needs you"; one it asks again, or '
                            'asks more than three things about, waits for you. Covey never says yes for you to using a real '
                            'device, installing, releasing, deploying or pushing: the agent is told to go on with '
                            'Waydroid, an emulator or the web, and a request stays open for your answer. '
                            'Permissions wait for you unless YOLO is on. YOLO still lets some safety checks ask (Claude '
                            'Code: commands it cannot read for sure, removals of top-level paths); Covey approves those '
                            'at once, attended or not, but refuses removing /, the home folder '
                            'or a top-level folder other than /tmp. Notifications for permissions and single '
                            'questions carry answer buttons and a reply. New chat only picks the agent, model, folder '
                            'and first message; YOLO, loop, failover and the answer mode are set in the chat. The folder is never '
                            'guessed: tap a recent project (its full path is under the name), find another folder, make a new '
                            'project or take Quick Chat. Only a project you have open, or whose + you tapped, is already '
                            'filled in, and the button names it: Start in covey.',
                      ),
                      (
                        'Move a chat to another project',
                        'Move to project… in the chat\'s menu (in the chat or the list) changes the folder its '
                            'agent works in: pick it, and the next message goes on there with the whole history. The '
                            'agent is told to follow the new project\'s rules. Requests and saved answers from the chat '
                            'move to the new project\'s panel; files stay where they are. Stop a working chat first. '
                            'Background chats and chats in a worktree cannot move.',
                      ),
                      (
                        'CPU for a chat',
                        'The CPU button in a chat (/cpu in the terminal) has two choices. Default: the agent and what '
                            'it starts are scheduled like everything else on the device. Least: they use the full CPU '
                            'while nothing else needs it, and otherwise only what is left; several such chats '
                            'share that equally. The choice is the chat\'s own, counts at once and also holds for '
                            'detached jobs while Covey is offline. Background chats and a chat that moves to another '
                            'agent keep it. On Linux systemd holds it (a group per chat in coveyspare.slice). A job '
                            'started with systemd-run is found through its chat\'s ID, within about 10 seconds: '
                            'start it with --setenv=COVEY_CHAT_ID="\$COVEY_CHAT_ID". Android and Linux without a user '
                            'session use the kernel\'s idle scheduling instead; no root or Shizuku is needed. There, '
                            'Default may reach work that already runs only after it ends. Work outside your user '
                            'session, such as Waydroid, still shares the CPU with the chat.',
                      ),
                      (
                        'Loop mode',
                        'The ∞ button under the message box (Loop in the chat\'s menu) opens its settings; it is '
                            'lit while the loop is on. Errors have their own settings (see Automatic retry). Loop sends your message ("continue" unless you write '
                            'another, such as "continue with the next task in PROGRESS.md") after each turn once the '
                            'agent\'s background shells and subagents have finished. The agent is told to say when '
                            'nothing is left or it cannot go on: a reply line LOOP-DONE: why, the file .covey-loop-done '
                            'in its folder, or the command covey chat loop-done "why" (Covey starts it with '
                            'COVEY_CHAT_ID). When every agent the chat may use is at its usage limit the loop does not '
                            'stop: it waits, shows "Waiting for quota" with Check now and Stop loop, and every 2 minutes '
                            're-reads the 5-hour and weekly limits; it continues on the first agent with room in both '
                            '(in the same chat when that is its own agent, else in a new one). The loop stops when '
                            'nothing is left, when three turns in a row do '
                            'no work or it loops more than 30 times in 10 minutes, the loop stops and calls you instead '
                            'of sending the message again: Ring until '
                            'I look repeats the alert tone until you open or dismiss the notification (Android\'s '
                            '"Agent loop needs you" channel; pick its tone with Choose the ringing tone; a sticky urgent '
                            'notification with a repeated sound on Linux), Notify once is an ordinary alert. Stopping '
                            'the loop yourself calls no one. "Use for new chats too" keeps them for the next chats on '
                            'that device. The same in Root, Shizuku and Standard: an ordinary '
                            'notification channel, no privileged sound control.',
                      ),
                      (
                        'Workspaces and workspace homes',
                        '~/@Projects is always a workspace home: each @ folder directly in it is a workspace, and each '
                            '@ folder in a workspace is a subworkspace. In Projects, tap the pencil beside the workspace chips to '
                            'see them all. Add workspace home adds another folder in your home, such as ~/@Work, on any '
                            'device; it shows as a workspace and its @ folders as subworkspaces. New workspace adds a name '
                            'to group chats under, without a folder. The bin deletes an empty workspace (its folder too, '
                            'never one with files in it). A home’s unlink button only takes it off the list and keeps its '
                            'files. A workspace with chats or projects has no bin: move or delete them first. The same in '
                            'Root, Shizuku and Standard.',
                      ),
                      (
                        'Borrow a project',
                        'Open Agents → ⋮ → Borrow from a device. Choose another device to borrow a folder '
                            'under ~/@Projects over a shared LAN. The verified copy includes working files such as '
                            '.env and skips Git history, symlinks and generated output. Selected Agent Hub credentials (the '
                            'lending device\'s store must be unlocked) stay in a private folder used by chats in the checkout. Return checks for owner edits '
                            'before applying your changes. The owner keeps their Git repository. The same transfer '
                            'runs in Termux Home on Standard, Shizuku and Root without an elevated permission.',
                      ),
                      (
                        'Accounts, seats and Server Agents',
                        'Quick Chat sits at the top of Projects. Use + to start a chat in a temporary folder. Agents → ⋮ → Profiles & Agent Hub opens the Agent Hub, then a device strip (This device first, then your paired devices) and one card per agent account of the picked device with the limits its seats share. '
                            'Another device shows its agents only when it gave this one Terminal and commands; otherwise its chip is marked and the tab says what to turn on there. '
                            'A seat is one sign-in of that account with its own token: + Seat signs in to the same '
                            'account again, so you can lend one seat to a phone and keep using another here; limits, '
                            'the warm-up and refill alerts belong to the account, so one warm-up starts the window for '
                            'every seat. Every signed-in seat can be lent: any paired device with Terminal and commands '
                            'may borrow it, with no lend switch; a signed-out sign-in is no seat and cannot be lent. '
                            'Tap a seat for what applies to it: use it in new terminals, Borrow to this device (on another '
                            'device\'s seat), Move to '
                            'another device (that device becomes its holder and home), Return a borrowed seat, Keep '
                            'it here, or Hand it to a third device. Each seat has one holder at a time, because '
                            'tokens rotate and two copies would sign each other out: while a seat moves it is parked '
                            '(not used) on the giver until the receiver confirms, Covey retries a move whose receiver '
                            'did not answer, and Cancel move asks the receiver first. A device that is off cannot lend '
                            'or take back its seats, so you can park seats on an always-on Server Agent: it lends '
                            'every seat it keeps to your devices and never runs an agent or asks its company anything, '
                            'so they never see a server address on your sign-ins. Your laptops warm up first, then phones, '
                            'then borrowed seats. Filters: All, Here, Lent, Borrowed. Delete seat in a seat\'s menu (⋮ on '
                            'a free Hub seat) removes only that seat, signed in or not, from this device, the Hub and '
                            'every other device; the profile\'s other seats stay, and a seat a chat is using is refused '
                            'until that chat stops. Sign in again on a signed-out Hub seat replaces it with a new one. '
                            'These moves use the same paired, encrypted '
                            'links on Standard, Shizuku and Root; no tier changes them.',
                      ),
                      (
                        'Export and import agents',
                        'Agents → ⋮ → Export agents writes this device\'s profiles, seats and groups to one file, '
                            'encrypted with a passphrase you choose; with the credentials PIN it can hold the Agent '
                            'Hub\'s credentials too. Import agents adds them on another device or after a reinstall, '
                            'and also reads the data folder of an old Covey. It never replaces a seat or credential '
                            'that is already there. Seats lent to another device and signed-out ones are left out and '
                            'named. Use an imported seat on one device only, because two copies sign each other out. '
                            'Without a screen: covey hub export FOLDER --credentials and covey hub import FILE. The '
                            'same on Standard, Shizuku and Root.',
                      ),
                      (
                        'Server Agent and relay',
                        'A Server Agent is Covey with no screen on an always-on machine: Add device → '
                            'install over SSH → Ghost mode → Server Agent. A new one only connects. When you turn on an '
                            'add-on on a device, that device tells your servers and they add its server part: Files brings '
                            'browsing and receiving files, Agents brings keeping and lending your sign-ins and sharing '
                            'projects, and Folder sync, Monitoring, Remote terminal and Developer tools bring theirs. When '
                            'the last device turns the add-on off, the server part goes too; what it saved, such as '
                            'sign-ins, stays there for next time. A server that is offline gets the change when it is '
                            'back. Settings → Add-ons → the server (or the server in Devices) shows its services, which '
                            'devices use them, and lets you change them yourself. Only devices the server allows '
                            'Terminal and commands can change it. A server from before this keeps the services it had. '
                            'No agent runs on a server. '
                            'Turn on Also relay for my devices and the same install relays '
                            'for your phones and laptops when they are not on one network (TCP 4317; the relay runs '
                            'inside covey-core, no second program), and this device adds it to its relays. On the '
                            'server itself: covey-core server setup --relay NAME --fleet OWNER_ID, server status, '
                            'server off (an ordinary device again), server relay off. Phones use it the same way on '
                            'Standard, Shizuku and Root; '
                            'a dozing phone is woken by push when the server has the push gateway set up.',
                      ),
                      (
                        'Accounts, warm-up and failover',
                        'Profiles & Agent Hub lists each account and its seats. Sign in to Claude Code, Codex, '
                            'Antigravity or Qwen Code from its ⋮ menu (Claude: open the page and paste its code; Codex: enter the '
                            'one-time code shown; Antigravity: paste Google\'s code; Qwen Code: allow the sign-in on its page). Each sign-in keeps only its '
                            'credentials apart (STATE/agentchat/signins/<agent>/<name>; Claude through '
                            'CLAUDE_SECURESTORAGE_CONFIG_DIR, Codex through CODEX_HOME with every other file linked '
                            'to ~/.codex and CODEX_SQLITE_HOME), so AGENTS.md and CLAUDE.md, MCP servers, skills, '
                            'settings, memories, history, CLI tools and agent credentials stay shared on the device. '
                            'Each Antigravity account runs with a private keyring (a small D-Bus bus serving only its '
                            'sign-in), which needs dbus-daemon (Android: pkg install dbus) and an agy with the login '
                            'command. ⋮ → Use in new terminals sets the sign-in terminals run (shell drop-ins; '
                            'covey-core chat use <agent> [name] does the same). aisw profiles are copied in once, the '
                            'first time this Covey starts, after which aisw can be uninstalled. Every signed-in OAuth '
                            'sign-in of the four agents can be lent to your paired devices that have Terminal and '
                            'commands: Claude Code, Codex, Qwen Code (its oauth_creds.json, under QWEN_HOME on the '
                            'borrower) and Antigravity (its private keyring file). Borrow a seat from another device (⋮), '
                            'or Borrow to this device on that device\'s seat, takes it immediately. The lender '
                            'cannot use the sign-in until the borrower returns it. Return writes back a refreshed token '
                            'and removes the borrower’s copy. A seat\'s sheet lists the token expiry times the provider exposes. '
                            'The borrower can warm a free 5-hour window and carries its warm-up record back. '
                            'Advanced sign-ins use a wrapper command (for example Claude through ch run --) or '
                            'a configuration folder (CLAUDE_CONFIG_DIR, CODEX_HOME). The keeper starts a free 5-hour window with one tiny prompt '
                            '(cheapest model, lowest effort, read-only, throwaway folder) so its reset clock runs, '
                            'never twice per window. Only one of your devices sends it: the agent reads the account\'s own '
                            'limits, skips a window whose reset clock already runs (another device, another name for the '
                            'same sign-in, or your own use started it), and paired devices take turns 2.5 minutes apart '
                            'by device ID, reading the limits again before their ping. It notifies you when a 5-hour or weekly window is full again, '
                            'early resets included. Chats with failover on move to the next account or agent when a '
                            'limit is reached, or when its account cannot sign in (signed out, or Antigravity\'s '
                            '"Verification Required"): the old agent stops, and the new chat gets "continue" in the same '
                            'folder to take over from the project\'s lock file, PROGRESS.md or handoff. Warm-up and '
                            'refill alerts are on by default on Linux and off on Android; a global switch turns every '
                            'warm-up off. Codex, Antigravity and Claude are warmed only when the sign-in reports a '
                            '5-hour window (a Claude plan with only a weekly window is never pinged). A sign-in whose limits fail because it expired or was revoked shows '
                            'Signed out with a Sign in button (the limits lists, New chat and Accounts), the device\'s '
                            'own Claude Code or Codex sign-in included. A chat\'s header shows its context (used / '
                            'window) and what is left of its 5-hour, weekly and monthly windows; tapping them shows '
                            'every sign-in\'s windows with their resets, which the laptop\'s sidebar lists too.',
                      ),
                      (
                        'Work plans',
                        'New chat shows a tile for every sign-in (each Codex profile, Antigravity account and '
                            'login) with its 5-hour and weekly bars. Tap tiles to pick agents in order; the numbers '
                            'show the line. Long press, right click or ⋮ makes one first in line or the unmetered '
                            'fallback. One tile is a plain chat; more, or a fallback, is a work plan. The chat starts '
                            'on the first one with quota; '
                            'at a limit the work moves down the list, and to the fallback only when all are out. '
                            'When the next message is sent on the fallback (yours, or loop mode\'s "continue"), Covey '
                            're-reads the plan\'s limits side by side and moves the work back to the first agent with '
                            'quota again. A looping chat on the fallback is also checked every 2 minutes and moves back '
                            'as soon as an agent has quota, stopping the fallback even in the middle of a turn. A full window counts as free once its reset time passes. An agent that '
                            'stopped at a limit and reports no limits is skipped for 30 minutes. YOLO carries across '
                            'agents as each one\'s own approve-everything mode.',
                      ),
                      (
                        'Model and effort',
                        'In a chat, the model pill above the message box switches the model and its effort '
                            'for the next turn. When an agent changes its model by itself (a safety check, or an '
                            'overloaded or retired model), the pill turns amber with the model that answers, and '
                            'the picker says why; pick your model there to go back. In New chat, each picked agent has a chip under the tiles: its '
                            'models are the ones that sign-in listed in its last chat on that device (STATE/'
                            'agentchat/models.json), "Agent\'s default" keeps the agent\'s own setting, and '
                            'Other model ID takes any model the agent accepts. In a work plan each agent keeps '
                            'its own model and effort.',
                      ),
                      (
                        'Continue when the limit refreshes',
                        'For work on a single profile, for example overnight: turn it on in Switch or manage '
                            'sign-ins, or on the usage-limit error itself. The chat stays on its sign-in, Covey '
                            're-reads the 5-hour and weekly limits every 2 minutes, and sends "continue" once both '
                            'have room. The device has to stay awake. Auto-switch at usage limits includes this, but may move the '
                            'work to another sign-in first.',
                      ),
                      (
                        'Automatic retry',
                        'A turn that ends on a temporary service error (overloaded or 529, other 5xx, 424 "model '
                            'connection was interrupted", a dropped stream or connection) is retried with "continue" '
                            'after 20 s, 1, 2, 5, 10 and 15 minutes (then every 15), without an alert. The ↻ button '
                            'under the message box (On errors in the chat\'s menu) sets how many times (off to 20) and '
                            'how Covey calls you when they run out: Ring until I look or Notify once (by default it '
                            'rings while the loop is on, because nobody watches the chat, and notifies otherwise), '
                            'apart from the loop\'s own alert. A banner and the sheet show the pending retry with Stop '
                            'retrying. A message from you, Stop retrying or stopping the chat cancels it, and a turn '
                            'that goes through resets the count. When the tries run out, a chat with failover or a '
                            'plan moves to the next agent; otherwise the chat (and its loop) stops and calls you. A '
                            'turn that fails with any other error, or an account that cannot sign in, calls you the '
                            'same way. Usage limits are not retried: they go to failover.',
                      ),
                      (
                        'Repeated failures (stuck)',
                        'Covey watches each chat for the same failure coming back: the same tool or command '
                            '(go test, flutter test, a driver tap) failing with the same error. Paths, line numbers, '
                            'times, durations and IDs are ignored, so an error that only moved still counts. After three '
                            'attempts (calls made together in one batch count once) the chat shows "Same error 3 '
                            'times" with the error and a Stronger model button that opens the model and effort '
                            'sheet. Covey never switches the model by itself. A success of that tool, a new model or '
                            'effort, or your next message clears the mark. Waiting and polling commands (sleep, '
                            'until, watch), commands stopped by a signal, a search that found nothing (grep exit 1) '
                            'and history the agent replays do not count. The chat list says "Repeats an error". '
                            'Agents → ⋮ → Agent settings → Repeated failures sets the threshold (2 to 5 times, or '
                            'off). Also tell the agent writes to the working agent that it repeats itself. The '
                            'section also lists, per agent, model and effort, how often a chat got stuck per tool '
                            'call, so you can compare models. Covey reads the list from GET /v1/chat/stuck. '
                            'Claude Code in a terminal is watched too: Covey adds a hook to its settings '
                            '(covey stuck install; covey stuck off stops adding it), and from the third identical '
                            'failure on, every further attempt tells Claude to stop retrying it the same way. Agents '
                            'read the same through the covey MCP: session_status shows stuck, and stuck_report lists '
                            'which models got stuck.',
                      ),
                      (
                        'Protocol checks',
                        'Agent CLIs update often. Covey records message types an agent sends that it does not '
                            'handle, and when a CLI\'s version changes it runs a two-turn chat on the cheapest model '
                            '(trying the agent\'s other logins if one is signed out) and notifies you if it fails, '
                            'and again when it passes. A check no login can run (out of quota, signed out, service down) '
                            'is marked Not checked, without an alert, and runs again six hours later. Agents → ⋮ → Agent settings shows each result and a Check now button; '
                            'on by default on Linux, opt-in on Android. Claude Code (ACP adapter) is a second way to '
                            'run Claude through Zed\'s adapter (npm @agentclientprotocol/claude-agent-acp), kept up to '
                            'date by Anthropic\'s Agent SDK, for when the stream-json protocol changes.',
                      ),
                      (
                        'Adding agents',
                        'An agent is a description, not a plugin: install its CLI in the terminal (on Android, '
                            'Covey\'s Termux) and it appears. STATE/agentchat/providers.json adds or overrides one: '
                            'id, name, protocol (claude, codex or acp), command, and optional terminal, usage, yolo '
                            'and env. Use it to start an agent through your own login wrapper.',
                      ),
                      (
                        'Tiers',
                        'Identical in Standard, Shizuku and Root: on Android the agents run as the app inside '
                            'Covey\'s Termux, with its environment, and the app talks to the agent over a private '
                            'Unix socket. Root and Shizuku add no speed or battery advantage. The app waits on a long '
                            'poll that returns when something changes, so an idle chat costs no wakeups. On a phone, '
                            'only the open chat is followed; the list stops refreshing and other chats keep working '
                            'on their device and reach you through notifications.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Agent CLI updates',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Unmetered only', true),
                    ],
                    summary:
                        'Covey stops the agent CLIs updating themselves and updates them itself: on an unmetered '
                        'network, or by copying a newer install from a paired device on the same network. The '
                        'Profiles & Agent Hub shows this device\'s Tool updates row (each device shows only its own); tap it '
                        'for each tool, Update now and the settings.',
                    rows: const [
                      (
                        'Holds',
                        'Claude Code: DISABLE_AUTOUPDATER in ~/.claude/settings.json and the environment. Codex: '
                            'check_for_update_on_startup = false in ~/.codex/config.toml (every Covey Codex sign-in links to it; aisw profiles too where aisw remains). '
                            'Antigravity: AGY_CLI_DISABLE_AUTO_UPDATE. Qwen Code, Gemini CLI and OpenCode: their '
                            'own auto-update settings. Shells get the variables from ~/.config/environment.d and '
                            'fish conf.d on Linux, \$PREFIX/etc/profile.d and fish conf.d in Termux. Other keys and '
                            'linked dotfiles are kept. Turn the switch off to stop writing them; delete the drop-ins '
                            'to undo.',
                      ),
                      (
                        'Unmetered',
                        'With free Wi-Fi names set (Settings in the sheet), only those networks count. Otherwise '
                            'the system decides: NetworkManager\'s metered flag on Linux (a tethered phone is '
                            'metered), Android\'s NOT_METERED capability on phones (mobile data and hotspots are '
                            'metered; Wi-Fi marked metered in Android settings too). Android gives Covey no Wi-Fi '
                            'name without location access, so there its own flag decides. Unknown counts as '
                            'metered. Update now on a metered network asks first.',
                      ),
                      (
                        'From a paired device',
                        'Every 15 minutes, a device asks paired devices it reaches directly on the LAN (never the '
                            'relay or Tailscale) what they have. A newer install of the same system and CPU is '
                            'copied as one TLS stream, checked with XXH64 after the copy, swapped in, and rolled '
                            'back if the new program does not report the expected version. Termux packages travel '
                            'the same way as the .deb files the other phone downloaded. Copies run on any network '
                            'because they never touch the internet. Needs Terminal and commands on the giving device.',
                      ),
                      (
                        'Automatic',
                        'Checks npm, Antigravity\'s changelog and apt every 6 hours (a few kilobytes). A tool '
                            'with a live chat waits until the chat is idle. Covey runs the CLI\'s own updater '
                            '(claude update, codex update, agy update, npm, apt) with the holds lifted for that '
                            'run only.',
                      ),
                      (
                        'CLIs that update themselves',
                        'Each CLI\'s own updater is turned off with its setting and variable. Antigravity ignores '
                            'its variable, so Covey also keeps its last-check stamp '
                            '(~/.gemini/antigravity-cli/last_check.timestamp) fresh: before Covey starts agy and '
                            'every 3 minutes, so agy believes it has just checked. Every 3 minutes Covey also '
                            'compares each CLI\'s program with the last one it saw; a change Covey did not make is '
                            'recorded in Activity (Tool updates sheet) and, on a metered network, shown in red on '
                            'the Tool updates row in Profiles & Agent Hub until you open the sheet. The same lines go to the debug log '
                            '(Settings → Diagnostics) when it is on. Standard, Shizuku and Root work the same way: '
                            'all CLIs run as Covey\'s own user, so a network block per app would also block Covey.',
                      ),
                      (
                        'Tiers',
                        'Identical in Standard, Shizuku and Root: everything runs as the app in Covey\'s Termux '
                            '(or as you on Linux), and the metered flag comes from an ordinary network callback '
                            'with no permission. Root and Shizuku add nothing here.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Browser in agent chats',
                    badges: const [
                      ('Android', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'Chat menu → Browser opens the Workspace browser above the chat, to watch a web app '
                        'the agent is building and tell it what you see. Links in replies open there too. It is '
                        'the same page as the terminal\'s browser pane: one page per phone, shown wherever you '
                        'opened it last.',
                    rows: const [
                      (
                        'Point at',
                        'The target button in the browser bar: the next tap on the page picks that element '
                            'instead of pressing it, and its selector, text and HTML go into the message box.',
                      ),
                      (
                        'Send to chat',
                        'The note button: puts the page\'s title and address, console errors and warnings since '
                            'the last send, and a screenshot path into the message box for your note. Screenshots '
                            'are saved in Covey\'s cache (`browser-shots`, the newest 20), where the agent can '
                            'open them. A chat that runs on another device gets no screenshot, since the file is '
                            'on this phone.',
                      ),
                      (
                        'Local addresses',
                        'A localhost link from a chat on another device points at that device, so Covey copies it '
                            'and says so instead of opening this phone\'s localhost.',
                      ),
                      (
                        'Agent control',
                        'With Agent control (CDP) on in the browser menu, agents in this phone\'s Termux can '
                            'drive the same page through 127.0.0.1:9222 while you watch it in the chat. Through the '
                            'Covey MCP they also open more tabs, switch and close them, show two side by side or '
                            'stacked, make the pane fill the terminal, and set a tab\'s viewport (the browser tool\'s '
                            'tabs, layout and resize actions). An agent in a chat on your laptop that this phone '
                            'operates reaches it the same way through the operator grant.',
                      ),
                      (
                        'Keyboard',
                        'Covey keys type into the page\'s fields; the device keyboard does when you chose it. '
                            'Root and Shizuku add nothing: the page is an ordinary WebView in Covey.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Covey MCP for agents',
                    badges: const [
                      ('Android & Linux', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        '`covey mcp` is an MCP server that gives any coding agent Covey\'s tools: its chat and '
                        'interaction mode, questions and alerts to you, your paired devices, the browser, ports, '
                        'files, commands, Developer Mode and the Agent Hub. `covey hub mcp add-covey` adds it to every '
                        'agent Covey manages; `covey mcp config` prints the lines for any other agent.',
                    rows: const [
                      (
                        'Same knowledge everywhere',
                        'An agent whose own rules file does not link ~/.afzl-covey/AGENTS.md (one you just installed '
                            'in a terminal) gets those shared rules in the server\'s instructions when it starts, the '
                            'hub\'s rules, memories, guides and session notes as MCP resources, and agent_rules for a '
                            'project\'s AGENTS.md and CLAUDE.md files, so it works like an agent Covey runs.',
                      ),
                      (
                        'Who runs it, who drives it',
                        'session_start begins an agent\'s session in one call: the mode, the project lock, recent '
                            'chats with their last request and reply, PROGRESS.md, memories, metered network and '
                            'credential state. session_status names the device the chat runs on, the device you '
                            'operate it from (your phone driving a laptop chat) and the mode. ask_user puts a question with buttons on the '
                            'operating device and in the chat; unattended, Covey answers it at once with the '
                            'recommended option. notify_user alerts, rings or vibrates any paired device that allows '
                            'it.',
                      ),
                      (
                        'Waking a device for an agent',
                        'When an agent\'s command, file or browser call finds a phone asleep, Covey wakes it once '
                            'with the same silent push the relay uses (no sound or vibration), waits for a direct LAN '
                            'or Tailscale link and retries. device_wake does it on request and can hold a phone awake '
                            'for a test over ADB (screen on, Doze off), restoring the recorded settings when the '
                            'time ends; adb_connect connects ADB over Wi-Fi. This works the same on Root, Shizuku and '
                            'Standard phones: the push wake needs no privilege, and the keep-awake settings go '
                            'through ADB from the laptop.',
                      ),
                      (
                        'Operator grant',
                        'Each message this device sends to a chat on another device carries a short-lived token '
                            '(12 hours by default; Agents → settings → Chats I operate on other devices). With it the '
                            'chat\'s agent may use this device\'s browser and ports (Developer Mode only when you '
                            'allow it), without the Terminal and commands permission. Only the token\'s hash is '
                            'stored here; it ends with the time, when you turn a scope off, or when the device is '
                            'revoked, and open tunnels close within a second.',
                      ),
                      (
                        'Signed-in browser',
                        'When the work needs an account this device is not signed in to, browser open with '
                            'accounts runs a laptop\'s browser with your logins (Signed-in browser in Chats I '
                            'operate on other devices, off by default). Chrome, Edge, Brave and Chromium profiles '
                            'are copied for the session; Firefox\'s cookies go into Covey\'s Chromium, and '
                            'tokens the session refreshes are written back to Firefox once it is closed, with a '
                            'backup of the old cookies.',
                      ),
                      (
                        'Dev servers on the phone',
                        'browser open with a localhost address of the laptop serves that port on the phone\'s '
                            'localhost first (port_expose), so the built-in browser, Chrome or an installed APK '
                            'reaches http://127.0.0.1:PORT. port_forward does the reverse. Both run over Covey\'s '
                            'current link (LAN, Tailscale, WireGuard or your relay).',
                      ),
                      (
                        'Privilege tiers',
                        'Standard, Shizuku and Root work the same: the server uses Covey\'s own links, the '
                            'built-in browser and app-private files. Root and Shizuku add no speed or battery '
                            'savings here.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Agent Hub folder and access from other devices',
                    badges: const [
                      ('Android & Linux', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'The agents\' shared rules (AGENTS.md), memories, guides and sessions live in '
                        '~/.afzl-covey. Agents → ⋮ → Profiles & Agent Hub → Agent Hub → Review moves them there from ~/AGENTS.md, '
                        '~/AGENTSMD and ~/@TempAgentSessions (or run `covey hub migrate` in a terminal).',
                    rows: const [
                      (
                        'The move',
                        'Covey lists every file, copies it without replacing anything, checks each copy '
                            'with XXH64, then points the paths inside the rules, memories and guides at the '
                            'new folder. Once every copy is verified and every agent\'s link points at the hub, '
                            '~/AGENTS.md, ~/AGENTSMD and ~/@TempAgentSessions are deleted: no copy is kept for '
                            'an undo. Credentials are not moved: they go into the encrypted store below.',
                      ),
                      (
                        'Agents\' links',
                        'Claude Code imports @~/.afzl-covey/AGENTS.md from ~/.claude/CLAUDE.md; Codex '
                            '(~/.codex and other Codex homes), Qwen, Gemini, Antigravity and opencode read '
                            'it through a symlink. An agent\'s own rules file is left alone. Repair on the Hub '
                            'screen (or `covey hub repair`) fixes a link that was replaced or removed.',
                      ),
                      (
                        'Another device',
                        'A paired device sees this hub only with the Agent Hub grant on its Access card: '
                            'Names only (entries, hosts and users), Read (Markdown files, and credential '
                            'values after this device\'s PIN), or Manage (add, edit and delete). It is off by '
                            'default and never follows tags or ACL rules; Terminal and commands does not '
                            'include it. The PIN is checked here, so this device\'s key never leaves it. '
                            'Moving files and repairing links work only on the device itself.',
                      ),
                      (
                        'MCP servers',
                        'One list in ~/.afzl-covey/mcp/servers.json, filled from the servers Claude Code, '
                            'Codex, Qwen, Gemini and Antigravity already have, with a switch per agent. Apply '
                            'rewrites only the MCP servers in each agent\'s config and keeps the old file for '
                            '7 days in ~/.afzl-covey/.rollback. Keys already in an agent\'s config stay there; '
                            'a server can take its keys from the credential store instead (covey secret env).',
                      ),
                      (
                        'Privilege',
                        'Everything here is ordinary file and socket work in the app\'s own Termux home: '
                            'the same in Standard, Shizuku and Root, with no speed or battery difference.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Agent Hub credentials (encrypted)',
                    badges: const [
                      ('Android & Linux', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'Agents → ⋮ → Profiles & Agent Hub → Agent Hub → Credentials → Encrypt keeps API keys, passwords, SSH logins, env '
                        'files and keystores in ~/.afzl-covey/secrets, encrypted with your PIN. Agents read '
                        'them with `covey secret get|env|file|ssh NAME` through Covey, never by path, and '
                        'ask for your PIN in their chat when they need it. If one is missing, the chat shows Add with its name '
                        'filled in: the value goes straight into the store, and the agent goes on.',
                    rows: const [
                      (
                        'Android Keystore and fingerprint',
                        'On a phone the store\'s device key is kept wrapped by a hardware-backed Android '
                            'Keystore key, so a copy of the app\'s files cannot open the store; the app hands '
                            'the key to the agent in memory when it starts. After a PIN unlock you can tick '
                            '"Unlock with fingerprint next time": the PIN is then kept under a Keystore key that '
                            'only a strong fingerprint opens, and adding a new fingerprint to the phone turns it '
                            'off until the PIN is entered again. Both are standard Android features: the same in '
                            'Standard, Shizuku and Root, with no speed or battery difference. The laptop keeps '
                            'its device key in the agent\'s private state (0600).',
                      ),
                      (
                        'Plain copies',
                        'Import encrypts each file in ~/.config/agent-secrets; Delete plain copies (the Hub\'s '
                            'Credentials menu, or `covey secret import --remove`) then deletes each plain file '
                            'whose stored value reads back byte for byte, while the store is unlocked. Files in '
                            'a symlinked project folder (another project\'s build reads them), changed files and '
                            'backups stay and are listed. Project loans and Roman Urdu read the store.',
                      ),
                      (
                        'Keys',
                        'Each value is sealed to the store\'s key (X25519 + AES-256-GCM), so agents can add or '
                            'replace credentials while it is locked. Opening it needs the PIN together with a '
                            'device key in Covey\'s private state (scrypt + HKDF), or the recovery key shown '
                            'once at set-up. Names, kinds, hosts and users are encrypted with the device key, so '
                            'agents on this device list them without the PIN; values always need it.',
                      ),
                      (
                        'Unlocking',
                        'For the whole device (5 min, 1 hour, 8 hours or until Lock), for one chat (New chat → '
                            'Unlock, or the chat menu) until it stops, or when an agent asks: the chat shows '
                            'Enter PIN and followed devices get a notification. The PIN goes to Covey only, '
                            'never into the conversation, the agent\'s input or the journal. Three wrong PINs '
                            'start a wait that doubles each time (30 s up to an hour). Any paired device '
                            'subscribed to or controlling a chat receives the PIN prompt and can enter '
                            'the PIN for that chat without an Agent Hub permission. Opening the laptop’s '
                            'whole Credentials store for a timed session still requires Agent Hub Manage. '
                            'The same permissions and speed apply across all Android privilege tiers.',
                      ),
                      (
                        'Terminal agents',
                        '`covey ai claude` (or another agent) picks one of its sign-ins and a new or saved '
                            'session (this folder or all, a page at a time) and runs the agent\'s own CLI on the '
                            'terminal, sized for a phone\'s 40-column tmux pane; `covey ai claude --last` skips the '
                            'questions (with no agent named it opens the Terminal chat screen). Sign-ins '
                            'move only credentials, so the agent reads its usual rules (~/.claude/CLAUDE.md, '
                            '~/.codex/AGENTS.md). If credentials are locked it offers to unlock them for that agent. '
                            'An agent started in a terminal, not from a Covey chat, has no chat to ask in. Start '
                            'it with `covey ai` or `covey secret shell -- claude` (or no command for a shell): you type '
                            'the PIN there, unechoed, and only that program and its children read credentials, '
                            'until it exits or 12 hours pass (`--minutes`). Closing the terminal locks it too; '
                            '`covey secret lock` ends it early, and the hub shows how many terminals are '
                            'unlocked. Otherwise a terminal agent reads only while the whole device is open.',
                      ),
                      (
                        'Other devices',
                        '`covey secret get --device NAME` reads a credential another paired device keeps '
                            '(it needs Terminal and commands there). That device decrypts it, so its key never '
                            'travels; the chat asks for that device\'s PIN.',
                      ),
                      (
                        'Rotating tokens',
                        'Tokens that refresh (OAuth) are marked Rotating: one device holds a use lease '
                            '(`covey secret lease`, 30 min), writes the new token back with `covey secret put` '
                            'and releases it, so a refresh on one device never breaks another. SSH logins, API '
                            'keys and passwords need no lease.',
                      ),
                      (
                        'Files',
                        '`covey secret file` and `covey secret ssh` put a value in a private file for 10 '
                            'minutes: on Linux in tmpfs (\$XDG_RUNTIME_DIR/covey-secrets), on Android in '
                            'Covey\'s private storage. Covey removes them when they expire and at every start. '
                            'A file an agent drops in ~/.afzl-covey/secrets/inbox is encrypted and removed '
                            'within 20 seconds.',
                      ),
                      (
                        'Tiers',
                        'Identical in Standard, Shizuku and Root: no permission or privilege is used. The '
                            'Android device key is an app-private file for now; a hardware-backed Android '
                            'Keystore key (and fingerprint unlock) comes later. Root adds nothing.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'tmux keys in Agents',
                    badges: const [
                      ('Hardware keyboard', false),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'On a laptop, or a phone with a keyboard attached, the Agents tab takes tmux\'s keys. '
                        'Press Ctrl+B, let go, then a key; a strip shows the choices meanwhile, and the key never '
                        'lands in the message box. Chats keep the order they were started in, like tmux windows, '
                        'so n and p do not jump when a chat gets busy.',
                    rows: const [
                      ('n / p', 'Next or previous chat, wrapping around.'),
                      ('l', 'The chat you had open before.'),
                      ('0–9', 'Chat by number, as Ctrl+B w numbers them.'),
                      ('c', 'New chat.'),
                      (
                        'w',
                        'Find a chat: type to filter, arrows and Enter to open, or a number while the filter '
                            'is empty.',
                      ),
                      (
                        'd, or Ctrl+D',
                        'Close the chat and go back to the list. Ctrl+D does this only when the message box is '
                            'empty, as it ends a shell only on an empty line.',
                      ),
                      ('?', 'This list.'),
                      (
                        'Drafts',
                        'An unsent message stays with its chat while Covey runs, however you switch away.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Prompt box and alerts from devices',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('No polling', true),
                    ],
                    summary:
                        'For Claude Code, Codex or any program in a terminal pane. The prompt box (the note icon '
                        'in the terminal bar) is a multi-line box to type or dictate into; Send pastes it into the '
                        'pane as one paste and presses Enter, Insert only pastes. Coding agents run as Agents '
                        'chats, which alert you themselves; the terminal agent alerts and their Claude and Codex '
                        'hooks were removed in 0.1.24.',
                    rows: const [
                      (
                        'Prompt box',
                        'Typed with the Covey keyboard; Dictate adds speech to what is already there. Programs '
                            'that turn on bracketed paste (Claude Code, Codex, fish, bash) receive a multi-line prompt '
                            'as one message instead of one line at a time. Closing the box keeps the draft for that '
                            'tab. It works on local and remote tabs, and can be put on a keyboard gesture as Prompt Box.',
                      ),
                      (
                        'Chats from devices',
                        'Agents → the devices icon (Chats from devices) chooses, per paired device, what this one '
                            'shows in the Agents tab and on Home: Chats and alerts (every chat, and its alerts and '
                            'covey notify --title … --body … messages ring here), Chats only (every chat, no alerts), '
                            'Started here (only chats you start there from this device; they still alert you) or '
                            'Hidden (none of its chats, and Covey stops checking it; kept on this device). Showing '
                            'every chat needs that device to give this one Terminal and commands.',
                      ),
                      (
                        'Old hooks',
                        'When the agent starts it removes the hooks earlier versions added: Claude Code\'s '
                            'PostToolUse, Notification, Stop and PermissionRequest entries and Codex\'s notify line '
                            'that run covey notify, keeping a .covey-backup copy. Your own hooks and notify commands '
                            'stay. The prompt hook that names tmux tabs after your prompt stays too.',
                      ),
                      (
                        'Delivery',
                        'Alerts go only to following devices that still have Terminal and commands, over mTLS: '
                            'direct routes first, then covey-relay. A relay dial to a dozing phone makes the relay '
                            'send a push that wakes it (Wake on demand). An unreachable device is retried after 20 s, '
                            'doubling up to 5 minutes, for an hour. Inside tmux, covey notify sends only while you are '
                            'away from that session (nobody attached, or nobody typed for 90 s).',
                      ),
                      (
                        'Tiers',
                        'Identical in Standard, Shizuku and Root: app-private files, a FileObserver and ordinary '
                            'notifications. Root and Shizuku add no speed or battery advantage here; a dozing phone is '
                            'woken by the relay push in every tier.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Find a device (ring, notify, vibrate)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('No polling', true),
                    ],
                    summary:
                        'Rings, notifies or vibrates a paired device: Find on its Devices page, or the bell in '
                        'Home\'s More menu (⋮ → Find a device) for all of them. Any hardware button on the rung phone stops it.',
                    rows: const [
                      (
                        'Modes',
                        'Ring plays the alarm sound on the alarm stream, raised to full volume, so it is heard '
                            'in silent and vibrate mode, with vibration and a full-screen page on the lock screen, '
                            'for up to a minute. The alarm volume is put back afterwards. Vibrate buzzes for about '
                            'four seconds, also in silent mode, with a silent notification. Notify posts an ordinary '
                            'notification with the phone\'s notification sound (silent mode applies). Stop ringing '
                            'silences a ring from the device that started it.',
                      ),
                      (
                        'Stopping',
                        'Volume keys stop it on the ring page, on the lock screen and with the screen off '
                            '(a remote-volume media session receives them). The power button stops it through the '
                            'screen turning off or on. The notification\'s Stop button and swiping it away work too. '
                            'On Linux it is a desktop notification, and Ring repeats the alarm sound until stopped '
                            'or a minute passes.',
                      ),
                      (
                        'Delivery and permission',
                        'The request goes over mTLS, direct first and then covey-relay. A dial to a dozing phone '
                            'makes the relay send a push (Wake on demand), so a phone in Doze rings within a few '
                            'seconds. The rung device accepts it from a paired device that may send it text '
                            '(Send text in that device\'s access), the same rule as agent alerts.',
                      ),
                      (
                        'Do Not Disturb',
                        'Alarms pass Do Not Disturb\'s default "Alarms" exception. If Do Not Disturb blocks alarms '
                            '(Total silence), the ring lifts it only when Covey has Do Not Disturb access '
                            '(Android Settings → Notifications → Do Not Disturb access), and restores it afterwards. '
                            'Root and Shizuku can grant that access once with cmd notification allow_dnd com.termux; '
                            'otherwise all three tiers behave the same, with no speed or battery difference.',
                      ),
                      (
                        'Xiaomi, HyperOS and other vendors',
                        'The ring page needs the vendor\'s "Show on lock screen" and "Display pop-up windows while '
                            'running in the background" permissions for Covey. Without them the phone still rings '
                            'and vibrates, and the notification and buttons stop it.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Covey traffic (Home)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Covey only', true),
                    ],
                    summary:
                        'Home shows only the traffic Covey itself moves, never the whole device\'s: tsnet, Covey, '
                        'Terminal (which includes SSH) and File transfers, each on its own row, with totals for the '
                        'last 24 hours or 7 days. Switch the rows between Service, Transport and Link. A dot beside '
                        'Remote desktop, File transfers or Terminal shows they are in use now; tap Terminal for the '
                        'programs using the network. The chevron opens Networks → Live traffic.',
                    rows: const [
                      (
                        'How it counts',
                        'Every Covey process (agent, commands, the app\'s Tailscale node) counts the bytes on its own '
                            'connections and leaves the totals in its state folder; the card adds them up since the '
                            'device started. A connection counts as File transfers or SSH while it serves that '
                            'request and as Covey (pairing, status, discovery, relay keepalives, alerts) otherwise. '
                            'On Android (Standard, Shizuku and Root alike) the terminal shares the app\'s network '
                            'counter, so its programs\' bytes are what that counter moved beyond Covey\'s own; '
                            'Covey counts them only while a terminal program other than a shell, tmux, an editor '
                            'or SSH through Covey runs (checked every 30 s). The rest is protocol overhead and the '
                            'app\'s own downloads, and is left out instead of showing as Terminal.',
                      ),
                      (
                        'Service, Transport, Link',
                        'Service counts each byte once by what it was for; the tsnet row is everything the app\'s '
                            'own Tailscale node carried, including SSH, files and terminal traffic inside it. '
                            'Transport (Direct LAN, Covey relay, Tailscale, WireGuard, Internet for the terminal) '
                            'and Link (Wi-Fi, Ethernet, Mobile data, Hotspot, USB, VPN) count bytes on the wire.',
                      ),
                      (
                        'Activity dots',
                        'Green while bytes flow, amber while a session is open but quiet. The arrow points into '
                            'the device when a paired device is using this one (agent SSH, Tailscale SSH, Termux\'s '
                            'OpenSSH, file requests, remote desktop) and out of it when this device uses a peer. '
                            'The tooltip names the device. Terminal\'s dot means an SSH shell or command session is '
                            'running with another device (a terminal tab, ssh, commands run over SSH); file copies '
                            'over SSH (SFTP, scp, rsync) count as file transfers, and the terminal\'s own internet '
                            'traffic shows no dot. Home has no separate SSH card any more.',
                      ),
                      (
                        '24 hours and 7 days',
                        'The agent samples the counts every hour (on Android it asks the app for its traffic '
                            'counter, which only the app can read), so the periods are accurate to about an hour. '
                            'Samples older than 8 days are dropped.',
                      ),
                      (
                        'Terminal programs',
                        'Tap Terminal for the programs in Covey\'s terminal with network connections open, '
                            'busiest first, with live rates per program. Linux lists them without root (programs '
                            'under Covey\'s tmux server). Android refuses the connection list to apps: Standard and '
                            'Shizuku show only the terminal\'s total, Root lists programs after Settings → Root → '
                            'Root link diagnostics. Neither keeps per-program history, so programs appear under Now '
                            'only; 24 h and 7 days show the terminal\'s totals.',
                      ),
                      (
                        'Terminal',
                        'Android: Termux runs as the Covey app, so Terminal is the app\'s own bytes (Android\'s '
                            'per-app counter) minus what Covey carried itself, plus terminal traffic through the '
                            'app\'s Tailscale SOCKS proxy. It is the same in all three tiers and costs no battery: '
                            'the counters are read only while Home is open. Linux cannot tell the terminal\'s '
                            'programs apart without root, so there the row totals only SSH (marked +). SSH shells, '
                            'commands and tunnels to and from paired devices count in the Terminal row too.',
                      ),
                      (
                        'Limits',
                        'The tsnet row comes from the Tailscale node\'s per-peer counters, which leave out control '
                            'and DERP overhead. Userspace WireGuard counts the streams inside the tunnel. Counts '
                            'restart when the device restarts, and the periods add up the boots inside them; after an '
                            'update, Terminal starts counting from the update.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Remote desktop (see and control screens)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Only screen changes are sent', true),
                    ],
                    summary:
                        'Open Devices → a device → Remote desktop to see and control a Linux (Wayland) '
                        'desktop or an Android phone. Choose Touch, Mouse (trackpad) or View only, plus '
                        'resolution, frame rate and a quality cap. A device can only see this screen after '
                        'you allow it: Devices → device → Remote desktop access (Off, View or Control), or an '
                        'ACL rule for desktop:view or desktop:control.',
                    rows: const [
                      (
                        'Protocol',
                        'covey-rd/1 over the paired, mutually authenticated TLS 1.3 connection (LAN, WireGuard or '
                            'Tailscale, whichever the device uses). Hardware H.264 in low-latency mode: no '
                            'B-frames, VBR with your cap as the ceiling, keyframes only on request. Frames are '
                            'sent only when the screen changes, plus a 1 s keepalive, so a still screen costs '
                            'almost nothing. If the network falls behind, stale frames are dropped and the '
                            'stream resumes at a fresh keyframe, and the bitrate adapts from viewer feedback.',
                      ),
                      (
                        'Linux host · Root',
                        'Used first when the agent may use root (passwordless sudo, or running as root). A '
                            'small helper started through sudo reads the display straight from the kernel (KMS) '
                            'and passes it to the agent without copying; the GPU converts and encodes it. No '
                            'approval dialog, any compositor, even the lock screen, and frames are sent only '
                            'when the screen actually changes. Mouse and keyboard go through virtual uinput '
                            'devices that disappear when the session ends. The hardware pointer is not in the '
                            'picture, so the viewer draws it. Turn it off with COVEY_DESKTOP_NO_ROOT=1 '
                            'in the agent\'s environment.',
                      ),
                      (
                        'Sound',
                        'Choose Sound when connecting (Off, 32 or 64 kbps). Opus, 20 ms packets, sent ahead '
                            'of the picture; silence sends nothing. Linux shares what its speakers play. Android '
                            '10+ shares what apps play (not calls or apps that block capture) and needs the '
                            'microphone permission for that: Root and Shizuku grant it automatically, Standard '
                            'asks in Networks → Services → Screen sharing → Share sound. Nothing is recorded from the microphone.',
                      ),
                      (
                        'Clipboard',
                        'Text copied on either side is pasted on the other, only for devices allowed to '
                            'control (clipboards often hold passwords). Linux hosts need wl-clipboard. On an '
                            'Android viewer, tap Send clipboard (Android shows a notice on every background '
                            'clipboard read). Android hosts send copies made while Covey is in front.',
                      ),
                      (
                        'Linux host · Portal',
                        'Without root: xdg-desktop-portal ScreenCast + RemoteDesktop with PipeWire and VA-API '
                            'encoding (x264 or OpenH264 otherwise). The first session shows your desktop\'s '
                            'approval dialog; later ones start without asking until you revoke it. Needs '
                            'GStreamer with the PipeWire plugin. When neither root nor the portal works, '
                            'Networks → Services → Screen sharing on the computer and the viewer\'s device page '
                            'say why (for example, no Wayland session or a missing GStreamer plugin).',
                      ),
                      (
                        'Android host · Standard',
                        'Networks → Services → Screen sharing → Share this phone\'s screen. Sharing keeps working while Covey runs in the '
                            'background, also after Android restarted it. Each session asks for permission on the '
                            'phone (Android rule); when Covey is in the background Android hides that prompt, so '
                            'a "wants to see this screen" notification opens it. While sharing is off, viewers '
                            'see why Remote desktop is unavailable instead of a greyed-out button. Control needs the "Covey remote control" accessibility '
                            'service: taps and swipes are replayed as gestures when the finger lifts, plus Back, '
                            'Home, Recents and text into the focused field. Without it the phone is view-only.',
                      ),
                      (
                        'Android host · Shizuku',
                        'Sessions start without a prompt and without the notification, also while Covey is in '
                            'the background: turning sharing on (or opening Networks → Services while Shizuku is granted) '
                            'pre-allows PROJECT_MEDIA and SYSTEM_ALERT_WINDOW. An InputManager '
                            'helper running as shell injects real-time multi-touch, mouse, wheel, keys and text, '
                            'so dragging and pinching follow your finger live instead of after it lifts.',
                      ),
                      (
                        'Android host · Root',
                        'Same as Shizuku, with the helper running as root. Capture speed, data use and battery '
                            'are the same in every tier because all of them use the same hardware encoder; Root '
                            'and Shizuku only add prompt-free start and live input, listed under Used automatically '
                            'in Settings → Root features and Shizuku features.',
                      ),
                      (
                        'Viewers',
                        'Android decodes with MediaCodec straight into the screen; Linux decodes with VA-API '
                            'into shared memory shown by the app. Video never passes through the Dart UI. The '
                            'top bar shows frame rate, data rate and round-trip time; Ctrl, Alt, Shift and Super '
                            'stay pressed for the next key.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Voice typing and Urdu → Roman Urdu',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Offline conversion', true),
                    ],
                    summary:
                        'In Termux, swipe up on Enter (as in termux-launcher) to open the voice box. Speak, check '
                        'the text, then Insert or Insert & Run. For Urdu, choose Voice typing language → Urdu → '
                        'Roman Urdu (or tap Roman Urdu in the voice box) to get text like "aap kaise hain?": the '
                        'recording is written down by Gemini on a paired device with your key (see Live mode). '
                        'Covey installs no system keyboard: voice '
                        'stays inside the app.',
                    rows: const [
                      (
                        'Engines',
                        'The Android speech service (on-device when available) or the Parakeet TDT 0.6B v3 model '
                            'downloaded in the app. Urdu uses the Android service (Parakeet has no Urdu), then Covey '
                            'converts the Urdu script on the phone: about 270 common words and phrases use their usual '
                            'chat spellings, other words are spelled phonetically, and English words, commands and '
                            'digits pass through. Nothing is capitalised, so dictated commands stay lowercase.',
                      ),
                      (
                        'Needs',
                        'The microphone permission and, for Urdu, a speech service with Urdu such as Speech '
                            'Services by Google. For offline Urdu, download Urdu under Android Settings → Speech or '
                            'Languages.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root work the same way with the same speed, accuracy and battery use; '
                            'recognition needs no privilege.',
                      ),
                      (
                        'Covey keyboard and device keyboard',
                        'On Android, Covey’s own keyboard opens in text boxes and in Termux. A physical keyboard '
                            'hides the Covey keyboard in text boxes. Turn on Use device keyboard to use your Android '
                            'keyboard in Termux too. Back closes Covey’s keyboard first. The Linux Terminal opens with '
                            'hardware input. Tap the keyboard button to show Covey’s keys. The keyboard is the '
                            'same in Standard, Shizuku and Root.',
                      ),
                      (
                        'Keyboard decoration',
                        'Covey keyboard settings (the keyboard\'s gear key) → Keyboard decoration lights the '
                            'border of each key at its normal thickness with one effect, picked from one '
                            'list: steady glow, rainbow wave, spectrum cycle, spiral, breathing, color wave, '
                            'shine, radar, marquee, spread, ambient ripple, wing flap, waterfall, starlight, '
                            'reactive keys or key-press ripple. Effects that move across the keys share one '
                            'direction, and single-color effects use one light color (the theme color unless '
                            'you pick another). Wing flap lights each key from its front edge like a clear keycap. A key texture (spider web, broken glass, or spill drips lit by the key light) can sit under any '
                            'effect. A skin is one JSON file that restyles the keys (colors, border width, '
                            'corner radius, an animated light and a key texture): import it under Keyboard '
                            'decoration → Skin, or place it in the skin folder (Android: '
                            '/data/data/com.termux/files/home/.covey/keyboard-skins, ~/.covey/keyboard-skins in '
                            'Covey\'s Terminal; Linux: ~/.local/share/covey/keyboard-skins). Skin → Copy guide '
                            'for an AI agent copies the format guide so an agent can write a skin for you. '
                            'Adjust animation speed and brightness for '
                            'text fields or the terminal. Decorations are off by default and preserve the '
                            'shared layout, flicks and touch targets. They animate while the keyboard is '
                            'visible and Covey is in front, and stand still when Android’s Remove animations '
                            'is on. Text boxes and the agent chat\'s text box and Send button light with the same '
                            'effect only while Covey\'s keyboard is on screen, in step with the keys, like the '
                            'terminal window above the terminal keyboard; otherwise they keep a steady glow '
                            'or their own border. Same speed and battery use in Standard, Shizuku and '
                            'Root.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Live mode and Read aloud (agent chats)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('English · Roman Urdu', true),
                    ],
                    summary:
                        'In an agent chat, tap the wave button (or ⋮ → Live: talk hands-free) and just talk. Covey '
                        'listens, sends what you said, shows the agent\'s text, commands and steps on screen as usual, '
                        'reads its progress notes, questions and complete reply aloud, then listens again. EN and '
                        'Roman Urdu switch the language; Talk interrupts Covey or adds a message while the agent works.',
                    rows: const [
                      (
                        'What is read',
                        'The agent\'s progress notes and replies, each as soon as it is complete, and its '
                            'questions with their choices. Code blocks, tables, links, inline commands, '
                            'folder paths and tool output are never read. ⋮ → Read replies aloud (or Settings → '
                            'Voice) does the same without Live mode. Agents can also call the covey MCP speak tool '
                            '(or covey operator say) for an end-of-task summary; it is spoken when Read aloud is on '
                            'and otherwise arrives as a quiet notification. Terminal agent apps are not read: their '
                            'screens redraw, so only the Agents tab is reliable.',
                      ),
                      (
                        'Roman Urdu',
                        'Android\'s recognizers have no Urdu on most phones (Google\'s on-device one has no Urdu '
                            'pack at all), so Roman Urdu is recorded on the phone (AAC, about 4 KB a second), sent '
                            'to the chat\'s device and written down by Gemini with the owner\'s own key '
                            '(gemini/api-key in the Agent Hub while it is unlocked, or GEMINI_API_KEY; about 2 s) or, without a key, by the '
                            'signed-in agy CLI there (about 20–30 s, on the agy plan), in Roman Urdu as it is typed '
                            'in chat, with English words kept. If that device has no key, this one and then the '
                            'other paired devices are tried. The voice box in Termux uses the same path. English '
                            'keeps Android\'s live recognizer.',
                      ),
                      (
                        'Offline Roman Urdu',
                        'Spoken Hindi and Urdu are the same everyday language, so Settings → Voice → Roman Urdu '
                            'speech can use Android\'s offline Hindi pack (Android 13+, when Google offers it; '
                            'Download asks Android to fetch it). Covey converts the Hindi script to Roman letters '
                            'on the phone (RomanHindi.kt), so only Roman text is ever shown, live while you '
                            'speak, with no network. Automatic uses the pack when it is installed and the '
                            'online path otherwise; Offline only never records for the network; Online only '
                            'always uses Gemini or agy, which knows Urdu words best. All three privilege tiers '
                            'behave the same: no root or Shizuku is involved.',
                      ),
                      (
                        'Listening',
                        'The microphone is off while Covey talks (no echo) and while the agent works. Questions '
                            'with one answer are answered by voice: say a choice\'s name, or first / doosra / third. '
                            'Permissions are always approved on screen. After three quiet listens the microphone '
                            'pauses until you tap Talk. The screen stays on while Live mode is open.',
                      ),
                      (
                        'Voices',
                        'Android text-to-speech: English uses the US voice, Roman Urdu the Indian English voice '
                            '(Settings → Voice shows which are installed), Urdu script the Urdu voice. Speech '
                            'ducks music. Linux reads with spd-say or espeak-ng when installed; Live mode needs '
                            'Android\'s speech recognizer.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root are identical: speech recognition and text-to-speech need no '
                            'privilege, and battery use is the recognizer\'s and the voice\'s own.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Terminal setup and backups',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary: 'The built-in Terminal uses Covey’s app-private Home. It can be set up from Terminal or Networks and does not require the standalone Termux app.',
                    rows: const [
                      (
                        'SSH',
                        'Set up the shell before using incoming Agent or Tailscale SSH on Android. OpenSSH installs separately and listens on the selected LAN link.',
                      ),
                      (
                        'Backup',
                        'Hidden files and .env files are included. Flutter, Go, Node, Rust and Python caches and build outputs are excluded by default. Restore keeps the previous Home beside the restored copy.',
                      ),
                      (
                        'Permissions',
                        'Standard, Shizuku and Root use the same setup, archive and SSH paths with identical speed and battery characteristics. Extra permissions are unnecessary.',
                      ),
                      (
                        'After a reboot',
                        'Android can leave the previous workspace frozen after a soft reboot. Terminal detects a tmux '
                            'workspace or Root background session that no longer answers, ends it and starts a fresh one. '
                            'A terminal that shows nothing for 10 seconds offers Restart session.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Selection, rename and archives',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Tap Select in a pane (or Select in an item menu) to pick several items, then copy or move '
                        'them to the other pane, compress them, add them to a vault, recycle or delete them with one '
                        'confirmation. Vault folders have the same selection for export and delete.',
                    rows: const [
                      (
                        'Archives',
                        'Compress creates ZIP (photos and videos are stored, not recompressed), TAR.GZ or TAR. '
                            'Extract opens .zip, .jar, .apk, .tar, .tar.gz/.tgz, .tar.bz2 and .gz into a new folder '
                            'next to the archive or in the other pane. .7z, .rar and .tar.xz are not supported yet.',
                      ),
                      (
                        'Safety',
                        'Extraction cannot write outside its new folder (zip-slip and link escapes are blocked), never '
                            'creates device files or setuid programs, stops before the storage is full, and never '
                            'overwrites: names get a (2) suffix instead. Rename refuses an existing name.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Instant moves',
                    badges: const [('Standard · Shizuku · Root', false)],
                    summary:
                        'Moving within one storage volume (for example Termux Home to Termux Home, or '
                        'inside Internal storage) is a single rename, whatever the folder size.',
                    rows: const [
                      (
                        'Across storages',
                        'Moves between volumes copy, verify with XXH64 and then remove the source. '
                            'Up to 500,000 items and 1 TiB per transfer. Existing names are never replaced.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'HTTP & FTP sharing (unpaired devices)',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('Read-only', true),
                    ],
                    summary:
                        'Share one file or folder with a browser, TV, or FTP client without pairing. '
                        'In Files, open an item menu and choose Share via HTTP / FTP…. '
                        'Manage links, passwords, expiry and ports in HTTP & FTP shares.',
                    rows: const [
                      (
                        'How it works',
                        'The running Covey agent serves every active share: HTTP on port 8780 '
                            '(a short link such as 192.168.1.5:8780/k7m3pq that can be typed by hand, plus a QR code, '
                            'folder ZIP and resumable downloads) '
                            'and passive FTP on port 2121 (the share user name logs in to that item only). '
                            'Only one agent serves a device, even when several run. On Linux the app serves '
                            'while it is open if the agent service has not been updated yet.',
                      ),
                      (
                        'Seeing and stopping shares',
                        'Files marks shared items with a broadcast icon and shows a banner while anything is shared; '
                            'the item menu shows the link or stops sharing. Home lists the running HTTP/FTP server '
                            'and each share with a Stop button. Settings → Share this app serves the installed APK '
                            '(named Covey-<version>.apk) for 24 hours so a nearby phone can install it from a browser.',
                      ),
                      (
                        'Safety',
                        'Nothing else on the device is reachable. Short codes have 6 characters from a 31-letter '
                            'alphabet (about 887 million codes); 8 wrong codes or passwords in a minute block that '
                            'address for a minute, so codes cannot be found by guessing. Symbolic links and special files are hidden, '
                            'uploads, renames and deletions are refused, and repeated wrong passwords are blocked '
                            'for a minute. By default only private LAN, link-local, loopback and Tailscale '
                            'addresses can connect. FTP sends its password unencrypted, so use it on trusted networks.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root serve shares the same way with identical speed and battery use. '
                            'Sharing Internal storage needs All files access; Termux Home needs no permission. '
                            'Ports below 1024 are not used, so Root is never required. On Linux, open the HTTP and '
                            'FTP ports (and an optional passive range) in a firewall such as UFW for your LAN only.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Gallery view and built-in viewers',
                    badges: const [
                      ('Standard · Shizuku · Root', false),
                      ('No extra libraries', true),
                    ],
                    summary:
                        'Switch any Files pane or vault folder between list and grid. Photos, videos, '
                        'audio and PDFs open in Covey.',
                    rows: const [
                      (
                        'How it streams',
                        'A private loopback server (127.0.0.1, random token per app session) serves the file with '
                            'HTTP ranges. Vault files decrypt only the 32 KiB chunks being read, so a video can be '
                            'played or seeked without decrypting the whole file first. The server exits with the app.',
                      ),
                      (
                        'Android',
                        'Photos: pinch to zoom, swipe between photos. Video and audio use the platform player. '
                            'PDF pages render with Android PdfRenderer in memory (a private cache file on Android 9 and 10). '
                            'The app allows cleartext only to 127.0.0.1.',
                      ),
                      (
                        'Linux and tiers',
                        'Linux shows photos in the app and opens video, audio and PDF streams in the default app. '
                            'Standard, Shizuku and Root use the same viewers with identical speed and battery use.',
                      ),
                    ],
                  ),
                  _infoCard(
                    context,
                    title: 'Vaults (encrypted folders)',
                    badges: const [
                      ('Cryptomator vault format 8', true),
                      ('Standard · Shizuku · Root', false),
                    ],
                    summary:
                        'Create as many encrypted vaults as you like. Files → Vaults, or the shield in Home\'s top bar. '
                        'Put a vault in a cloud-synced folder to keep an encrypted copy off the device.',
                    rows: const [
                      (
                        'Encryption',
                        'Names use AES-SIV and contents use AES-256-GCM in 32 KiB chunks. The passphrase '
                            'protects the master keys with scrypt. Vaults use the Cryptomator format, '
                            'so Cryptomator-compatible apps can open them. There is no passphrase recovery. '
                            'Changing the passphrase removes masterkey backups, so the old passphrase stops working.',
                      ),
                      (
                        'Using a vault',
                        'Unlock to browse, add files or folders (Add to vault… in Files), preview text, '
                            'export (decrypt) to a folder, rename and delete. Each encrypted file is read back and '
                            'checked with XXH64, exports are verified on the target, and nothing is overwritten. '
                            'Exports must go outside the vault folder, so no plain copy is synced with it. '
                            'Unlocked keys stay in app memory only and lock after 10 idle minutes.',
                      ),
                      (
                        'Open with password',
                        'Every password opens its own vault, and the app never lists these vaults. A password that '
                            'matches none opens an empty vault that is written to disk only when you add a file or folder, '
                            'so someone trying passwords cannot tell which ones exist or how many vaults there are. '
                            'The vault folder name is a scrypt hash of the password with a per-store salt, and opening '
                            'costs the same work whether or not the vault exists. Passwords need 4 or more characters. '
                            'A typo opens a different, empty vault, so check the password before adding files. '
                            'Password vaults lock when you leave them. They live in the app’s private folder by default '
                            '(erased if the app is uninstalled or its data is cleared); Vaults → menu → Password vault folder '
                            'moves new ones elsewhere. Someone who can read that folder still sees how many vault folders exist.',
                      ),
                      (
                        'Tiers',
                        'Standard, Shizuku and Root use the same encryption with identical speed and battery use. '
                            'Vaults in Internal storage need All files access; vaults in Termux Home need no permission.',
                      ),
                    ],
                  ),
                ],

                if (_showSection(
                  'binaries',
                  'termux targetSdk 28 29 36 selinux w^x untrusted_app app_data_file gobinarymanager hot swap flutter run apk',
                )) ...[
                  _sectionHeader(
                    context,
                    Icons.memory_outlined,
                    'Go Core Binaries, Hot-Swap & How Termux Differs',
                    'Why APK packaging, SELinux W^X, and targetSdk affect binary execution',
                  ),
                  _infoCard(
                    context,
                    title: 'Why Termux runs unpacked binaries without APK rebuilds',
                    badges: const [
                      ('Termux: targetSdk 28', true),
                      ('Covey: targetSdk 28', true),
                    ],
                    summary: 'Android enforces strict SELinux W^X rules based on an app\'s targetSdkVersion, not whether the phone has internet or Play Store.',
                    rows: const [
                      (
                        'targetSdk >= 29 (Android 10+ W^X)',
                        'Apps targeting SDK 29+ run in the untrusted_app SELinux domain where execve() on writable app_data_file directories (filesDir) is denied by the kernel (Permission denied / error=13). Only nativeLibraryDir executables inside the APK (apk_data_file) may be execve()d directly.',
                      ),
                      (
                        'targetSdk 28 (Termux & Covey hot-swap)',
                        'Both Termux and Covey (build.gradle.kts) pin targetSdk = 28, placing the process in untrusted_app_28 where app_data_file retains execute rights. That allows GoBinaryManager to extract, verify, and execute updated Go binaries directly in filesDir/covey/hotbin without rebuilding the APK.',
                      ),
                      (
                        'Covey GoBinaryManager & Hot Iteration',
                        'GoBinaryManager (Settings -> Go core libraries) tracks loaded versions & XXH64, replaces and deletes old binaries cleanly on Flutter Hot Restart or Reload, and falls back safely to bundled libcovey_*.so if needed. Keep flutter run -d <serial> -v attached for ~1s Dart UI Hot Reload.',
                      ),
                      (
                        'Termux bootstrap and packages',
                        'Covey downloads and verifies the Termux base, which includes Bash, the package manager '
                            'and termux-tools. On first launch after each APK update, Covey migrates the existing '
                            'environment for the installed app and Go core on the Finishing the update screen, '
                            'before the app opens. Once, Covey checks every Termux mirror (a few KB each, '
                            'then a small download from the closest five), keeps the two or three fastest '
                            'up-to-date ones in chosen_mirrors, points apt at the fastest and deletes the '
                            'other mirror files; \$PREFIX/etc/covey/mirrors.json records the choice, and '
                            'deleting it makes the next setup check again. A new Termux then runs '
                            'apt update and a full upgrade. Setup installs Fish, tmux '
                            'and other shell tools separately. In a Covey '
                            'Termux shell, use pkg install termux-tools to update the package. Package tools load '
                            'Termux libraries first. The Fastfetch launcher prioritizes Android libraries for its '
                            'media and unwind dependencies. The same setup runs as the app user in Standard, Shizuku and Root.',
                      ),
                    ],
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}
