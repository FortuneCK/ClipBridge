import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "app.clipbridge"
    compileSdk = 35

    defaultConfig {
        applicationId = "app.clipbridge"
        minSdk = 26
        targetSdk = 34
        versionCode = 8
        versionName = "0.8"
    }

    // The permanent release key. It is never stored in the repo: it comes from
    // android/keystore.properties on your own computer (git ignores it), or
    // from environment variables in the GitHub build (set from repo secrets).
    val keyProps = Properties().apply {
        val f = rootProject.file("keystore.properties")
        if (f.exists()) f.inputStream().use { load(it) }
    }
    fun key(name: String, env: String): String? =
        keyProps.getProperty(name) ?: System.getenv(env)?.takeIf { it.isNotBlank() }
    val storePath = key("storeFile", "CB_KEYSTORE_FILE")

    signingConfigs {
        if (storePath != null) {
            create("release") {
                storeFile = rootProject.file(storePath)
                storePassword = key("storePassword", "CB_KEYSTORE_PASSWORD")
                keyAlias = key("keyAlias", "CB_KEY_ALIAS") ?: "clipbridge"
                keyPassword = key("keyPassword", "CB_KEY_PASSWORD") ?: storePassword
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            // Without the key (a fork, or a fresh checkout), fall back to the
            // debug key so the build still produces an installable APK.
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.google.android.material:material:1.12.0")
    implementation("androidx.recyclerview:recyclerview:1.3.2")
    implementation("androidx.coordinatorlayout:coordinatorlayout:1.2.0")
    // QR scanning through Google Play services: no camera permission needed.
    implementation("com.google.android.gms:play-services-code-scanner:16.1.0")
    // Draws the pairing QR code on the Devices screen.
    implementation("com.google.zxing:core:3.5.3")
}
