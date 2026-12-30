import java.util.Properties

plugins {
    id("com.android.application")
    // The Flutter Gradle Plugin must be applied after the Android and Kotlin Gradle plugins.
    id("dev.flutter.flutter-gradle-plugin")
}

val keystorePropsFile = rootProject.file("key.properties")
val keystoreProps = Properties().apply {
    if (keystorePropsFile.exists()) {
        keystorePropsFile.inputStream().use { load(it) }
    }
}
val releaseStorePath = keystoreProps.getProperty("storeFile")
    ?: System.getenv("ANDROID_KEYSTORE_PATH")
val releaseStoreFile = releaseStorePath?.takeIf { it.isNotBlank() }?.let { file(it) }?.takeIf { it.exists() }

android {
    namespace = "com.afzaltahir.covey"
    compileSdk = 36
    buildToolsVersion = "36.0.0"
    ndkVersion = "28.2.13676358"

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    defaultConfig {
        // Covey installs as com.termux so Termux packages run unmodified: their
        // paths and RUNPATH name /data/data/com.termux. See docs/WHY_COM_TERMUX.md.
        // The Kotlin namespace stays com.afzaltahir.covey.
        applicationId = "com.termux"
        // You can update the following values to match your application needs.
        // For more information, see: https://flutter.dev/to/review-gradle-config.
        minSdk = 28
        // Pinned to 28 so SELinux untrusted_app_28 retains app_data_file exec for hot-swapping Go binaries (same mechanism as Termux).
        targetSdk = 28
        // Keep the version code from pubspec.yaml for every APK, including ABI-specific releases.
        versionCode = flutter.versionCode
        versionName = flutter.versionName
    }

    signingConfigs {
        if (releaseStoreFile != null) {
            create("release") {
                storeFile = releaseStoreFile
                storePassword = keystoreProps.getProperty("storePassword")
                    ?: System.getenv("ANDROID_KEYSTORE_PASSWORD")
                keyAlias = keystoreProps.getProperty("keyAlias")
                    ?: System.getenv("ANDROID_KEY_ALIAS")
                keyPassword = keystoreProps.getProperty("keyPassword")
                    ?: System.getenv("ANDROID_KEY_PASSWORD")
            }
        }
    }

    buildTypes {
        debug {
            // With the release key on this machine (key.properties), debug builds
            // share the GitHub release certificate, so `flutter run` can install
            // over a release Covey on a phone and keep its data.
            signingConfig = signingConfigs.findByName("release")
                ?: signingConfigs.getByName("debug")
        }
        release {
            // Use the persistent release keystore when configured; fall back to debug for unconfigured forks/PRs.
            signingConfig = signingConfigs.findByName("release")
                ?: signingConfigs.getByName("debug")
        }
    }
    packaging {
        jniLibs {
            // Flutter filters its own engine, but other plugins and previous builds
            // can leave native libraries for unrelated ABIs in a single-target APK.
            val targets = project.findProperty("target-platform")?.toString()?.split(",").orEmpty()
            val abis = mapOf("android-arm" to "armeabi-v7a", "android-arm64" to "arm64-v8a", "android-x64" to "x86_64")
            if (targets.size == 1 && targets.single() in abis) {
                abis.filterKeys { it != targets.single() }.values.forEach { excludes += "**/$it/*.so" }
            }
            useLegacyPackaging = true
            // These executables are stripped by their Go/NDK build scripts.
            keepDebugSymbols += "**/libcovey_*.so"
        }
    }
    lint {
        // Intentional API 28 target for Termux/app_data_file exec compatibility; distributed via GitHub Releases rather than Google Play.
        disable += "ExpiredTargetSdkVersion"
    }
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

flutter {
    source = "../.."
}

dependencies {
    implementation("dev.rikka.shizuku:api:13.1.5")
    implementation("dev.rikka.shizuku:provider:13.1.5")
    // On-device speech-to-text (Parakeet TDT) for Terminal voice typing.
    implementation("com.google.ai.edge.litert:litert:1.4.2")
    // Document-start scripts in every frame of the terminal browser (Covey keyboard input hints).
    implementation("androidx.webkit:webkit:1.15.0")
    // Wake on demand: push wakes through Firebase Cloud Messaging. Firebase is configured at
    // runtime from the owner's relay (PushWake.kt), so there is no google-services plugin.
    implementation("com.google.firebase:firebase-messaging:26.0.2")
    testImplementation("junit:junit:4.12")
}
