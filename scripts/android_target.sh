#!/usr/bin/env bash
# Shared ABI mapping for Android package and executable builds.
android_arch=${COVEY_ANDROID_ARCH:-arm64}
case "$android_arch" in
  arm64) android_abi=arm64-v8a; android_triple=aarch64-linux-android ;;
  amd64) android_abi=x86_64; android_triple=x86_64-linux-android ;;
  arm) android_abi=armeabi-v7a; android_triple=armv7a-linux-androideabi; export GOARM=7 ;;
  *) echo "Unsupported Android architecture: $android_arch" >&2; exit 2 ;;
esac
sdk_root=${ANDROID_SDK_ROOT:-${ANDROID_HOME:-}}
if [[ -z "$sdk_root" ]]; then
  sdk_properties="$(dirname "${BASH_SOURCE[0]}")/../app/android/local.properties"
  if [[ -r "$sdk_properties" ]]; then
    sdk_root=$(sed -nE 's/^[[:blank:]]*sdk\.dir[[:blank:]]*=[[:blank:]]*//p' "$sdk_properties" | tail -n 1)
    sdk_root=${sdk_root%$'\r'}
  fi
fi
if [[ -z "$sdk_root" ]]; then
  echo "Set sdk.dir in app/android/local.properties, ANDROID_HOME, or ANDROID_SDK_ROOT." >&2
  return 1
fi
ndk_path=${COVEY_NDK:-$sdk_root/ndk/28.2.13676358}
compiler="$ndk_path/toolchains/llvm/prebuilt/linux-x86_64/bin/${android_triple}28-clang"
if [[ ! -x "$compiler" ]]; then
  echo "Android NDK compiler not found at $compiler" >&2
  return 1
fi
android_output="artifacts/android-$android_arch"
android_jni="app/android/app/src/main/jniLibs/$android_abi"
