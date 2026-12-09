# Why Covey installs as `com.termux`

Since the release after 0.1.8, the Android app's package name (`applicationId`) is `com.termux`. Earlier builds used `com.afzaltahir.covey`. The Kotlin namespace, the source folders and the Linux desktop IDs (D-Bus names, `StartupWMClass`, the GTK application ID) keep `com.afzaltahir.covey`; only the Android install identity changed.

## The reason

Covey includes a full Termux environment with apt, fish, tmux, OpenSSH and the official Termux packages. Each Termux package is compiled for one fixed place:

- programs look for their files in `/data/data/com.termux/files/usr` and `/data/data/com.termux/files/home`;
- shared libraries are found through the compiled-in `RUNPATH=/data/data/com.termux/files/usr/lib`;
- scripts start with `#!/data/data/com.termux/files/usr/bin/...`, and configuration files name the same paths.

Under its own package name, Covey's data folder was `/data/data/com.afzaltahir.covey`, so none of those paths existed. To make the packages work anyway, Covey had to:

- set `LD_LIBRARY_PATH` so programs found their libraries;
- preload a path-translation shim (`libcovey_termux_adapt.so`) that rewrote file paths, `exec` calls and shebangs;
- rewrite text files after every package install and patch fixed strings in OpenSSH binaries.

This worked for most programs, but those settings leaked into Android's own programs. `app_process` (which runs `am`, `pm` and Shizuku's `rish`) failed to start, and `cmd` hung. Covey fixed this in the shim, but every new package and every new kind of program could expose another case.

The official Termux app needs none of this, because its data folder is `/data/data/com.termux`. Installing Covey as `com.termux` gives it the same folder, so the paths compiled into the packages are real. The built-in Termux uses Termux's own layout:

| Folder | Path |
| --- | --- |
| Prefix (`$PREFIX`) | `/data/data/com.termux/files/usr` |
| Home (`$HOME`) | `/data/data/com.termux/files/home` |
| Cache | `/data/data/com.termux/cache` |
| Covey state | `/data/data/com.termux/files/covey` |

The shell environment now matches the Termux app (`termux-app`'s `TermuxShellEnvironment` and `termux-tools`' `login`):

- no `LD_LIBRARY_PATH`, because Termux binaries find their libraries through `DT_RUNPATH`;
- `LD_PRELOAD=$PREFIX/lib/libtermux-exec-ld-preload.so` (Termux's own `termux-exec`), which runs scripts without a `#!` line through `$PREFIX/bin/sh` and clears `LD_PRELOAD`/`LD_LIBRARY_PATH` for Android's own programs under `/system`;
- apt and dpkg use their compiled-in configuration, with no Covey `apt.conf` and no post-install rewriting;
- OpenSSH binaries are left as packaged.

The shim, its `apt` hook, the file rewriting and the OpenSSH string patches were removed. Like the Termux app, Covey's Termux works for the primary Android user only.

## Alternatives that were rejected

- **Our own package repository** for `com.afzaltahir.covey`: rebuilding thousands of packages for a new prefix and hosting them. GitHub Actions minutes are free for public repositories, but the build, storage and continuous maintenance are not. termux-launcher's `io.vaj.tl` edition was deprecated for this reason.
- **A `com.termux` helper app sharing a user ID with Covey**: Android cannot add `sharedUserId` to an app that is already installed, and both apps would need the same signing key.
- **Forking termux-app**: Covey contains no termux-app code. Forks are hidden from GitHub search by default, and termux-app is GPLv3-only, so a fork adds licensing ties without making the packages work any better.

## What this means for you

- **Covey replaces the official Termux app.** Android allows only one app per package name, so the official Termux (F-Droid, GitHub or Google Play) cannot be installed beside Covey. App stores may list an "update" for Termux; it fails because the signing keys differ. Ignore it.
- **Termux add-ons (Termux:API, Termux:Widget, Termux:Boot and others) do not work with Covey.** They share a user ID with `com.termux` and must be signed with the same key as the app they join.
- **Covey is not "Termux".** It is a separate app with its own name, icon and signing key that uses Termux's package name and packages. Please report problems with Covey to Covey, not to the Termux project.
- **The packages come from the official Termux repositories** through their public mirrors, exactly as in the Termux app. Each package keeps its own upstream licence (see below).

## Moving from `com.afzaltahir.covey`

Android treats a new package name as a new app, so the move is a backup and restore:

1. In the old app: **Settings → Back up Covey data** (identity, pairings, settings, vaults list) and **Termux settings → Back up Termux Home**. Copy both files somewhere safe, such as shared storage.
2. Install the new Covey APK (`com.termux`). It installs beside the old app.
3. In the new app: **Restore Covey data**, then **Restore Termux Home**. The restore rewrites old paths, including the old `files/terminal/files/usr` and `files/terminal/files/home` layout, to the new folders.
4. Open the built-in Termux once so it sets up its prefix, then reinstall extra packages with `pkg install`. The prefix is not part of the Home backup.
5. Grant permissions again: Shizuku (Settings → Shizuku), notifications, battery exemption, and Root if you use it.
6. When everything works, uninstall the old `com.afzaltahir.covey` app.

Push wake (FCM) needs a Firebase Android app registered for `com.termux`. The relay's push configuration can carry `app_ids` (a map from package name to Firebase app ID), so one relay serves both the old and the new package during the move.

## Using the Termux package repositories

Covey downloads the Termux bootstrap from the `termux/termux-packages` GitHub releases and installs packages from the official Termux apt mirrors, as the Termux app does. This is allowed:

- the repositories and mirrors are public apt repositories with no usage terms beyond the packages' own licences;
- per `termux-packages/LICENSE.md`, each package's build scripts and patches carry the package's own licence, and the build infrastructure is Apache-2.0;
- every package is free software under its upstream licence (GPL, MIT, BSD, Apache and others). Covey does not redistribute the packages; each device downloads them from Termux's mirrors, where Termux publishes the matching sources.

termux-launcher's `com.termux` edition does the same. Please be considerate of the mirrors: Covey picks a fast mirror once and uses apt's normal caching.
