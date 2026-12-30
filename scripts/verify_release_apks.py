#!/usr/bin/env python3
"""Validate signed APKs and the files required by each release build."""

import argparse
import re
import subprocess
import zipfile
from pathlib import Path

PACKAGE_ID = "com.termux"  # see docs/WHY_COM_TERMUX.md
# Public signing certificate from the v1.0.0 GitHub release, used by Android to
# accept in-place upgrades. Artifact content hashes use XXH64 separately.
RELEASE_SIGNER = "43d1ccff372887ac36d354827666feffcb0c1a459bd2e7064571ed1fe50051f6"
ABIS = {"arm64-v8a": "arm64", "armeabi-v7a": "arm", "x86_64": "amd64"}
NATIVE = {f"libcovey_{role}.so" for role in ("core", "sync", "tailnet", "wg")}
NATIVE.update(("libflutter.so", "libapp.so"))
ASSETS = "assets/flutter_assets/assets/bin/"


def verify_apk(apk: Path, abis: set[str], version: str, code: str, tools: Path, slim: bool = False):
    badging = subprocess.check_output([tools / "aapt", "dump", "badging", apk], text=True)
    package = re.search(r"^package: name='([^']+)' versionCode='([^']+)' versionName='([^']+)'", badging, re.M)
    if package is None or package.groups() != (PACKAGE_ID, code, version):
        raise ValueError(f"{apk.name} has an unexpected package or Android version.")
    if "name='android.permission.REQUEST_INSTALL_PACKAGES'" not in badging:
        raise ValueError(f"{apk.name} lacks the permission for the system update installer.")

    signing = subprocess.check_output([tools / "apksigner", "verify", "--print-certs", apk], text=True)
    # Older apksigner prints "Signer #1 certificate ...", build-tools 37+
    # prints one line per scheme ("V2 Signer: certificate ...").
    signers = re.findall(r"^(?:Signer #\d+|V\d+(?:\.\d+)? Signer:) certificate SHA-256 digest: ([0-9a-fA-F]+)$", signing, re.M)
    if not signers or {signer.lower() for signer in signers} != {RELEASE_SIGNER}:
        raise ValueError(f"{apk.name} does not match the published Android release signer.")

    with zipfile.ZipFile(apk) as archive:
        sizes = {entry.filename: entry.file_size for entry in archive.infolist()}
    actual_abis = {name.split("/")[1] for name in sizes if name.startswith("lib/") and name.endswith(".so")}
    if actual_abis != abis:
        raise ValueError(f"{apk.name} supports {sorted(actual_abis)}, expected {sorted(abis)}.")
    required = {f"lib/{abi}/{name}" for abi in abis for name in NATIVE}
    # Every APK also carries Linux amd64 SSH binaries and either native or bundled Android arm64 binaries.
    notice_arches = {ABIS[abi] for abi in abis} | {"amd64", "arm64"}
    required.update(f"assets/covey-notices/GO-{arch}.txt" for arch in notice_arches)
    required.update(
        f"assets/covey-notices/{name}.txt"
        for name in ("syncthing-v2.1.7", "shizuku-api-v13.1.5")
    )
    required.update(f"{ASSETS}linux-x86_64-covey-{role}.gzbin" for role in ("core", "sync"))
    fallback = {f"{ASSETS}android-arm64-libcovey_{role}.gzbin" for role in ("core", "sync")}
    if abis != {"arm64-v8a"}:
        required.update(fallback)
    elif fallback.intersection(sizes):
        raise ValueError(f"{apk.name} contains a second copy of its native Termux SSH binaries.")
    if slim:
        # These ship as signed packages instead (scripts/build_addons.sh), so none may remain here.
        packaged = {name for name in sizes if name.startswith(ASSETS) and name.endswith(".gzbin")}
        packaged.update(name for name in sizes if name.endswith("/libcovey_sync.so"))
        if packaged:
            raise ValueError(f"{apk.name} is not slim: {sorted(packaged)}")
        required = {name for name in required if not name.endswith((".gzbin", "/libcovey_sync.so"))}
    missing = sorted(name for name in required if not sizes.get(name))
    if missing:
        raise ValueError(f"{apk.name} lacks required contents: {missing}")
    if not 0 < apk.stat().st_size <= 1024**3:
        raise ValueError(f"{apk.name} exceeds the Android in-app update size limit.")
    print(f"{apk.name}: {apk.stat().st_size / 2**20:.2f} MiB, {version} ({code}), {', '.join(sorted(abis))}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("version")
    parser.add_argument("version_code")
    parser.add_argument("build_tools", type=Path)
    parser.add_argument("--only", nargs="+", metavar="VARIANT",
                        help="verify only these APK variants (for parallel builds)")
    parser.add_argument("--slim", action="store_true",
                        help="require the packaged payloads to be absent from the app")
    args = parser.parse_args()
    variants = {name: {name} for name in ABIS}
    variants["universal"] = set(ABIS)
    if args.only:
        unknown = set(args.only) - set(variants)
        if unknown:
            parser.error(f"unknown variants: {sorted(unknown)}")
        variants = {name: variants[name] for name in args.only}
    for name, abis in variants.items():
        apk = args.directory / f"covey-android-{name}.apk"
        verify_apk(apk, abis, args.version, args.version_code, args.build_tools, args.slim)


if __name__ == "__main__":
    main()
