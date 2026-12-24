plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// vYEAR.MONTH.PATCH from git on every build, or the release's -P values.
apply(from = rootProject.file("../sand-version.gradle.kts"))
val sandVersionName = extra["sandVersionName"] as String
val sandVersionCode = extra["sandVersionCode"] as Int

android {
    namespace = "com.sandvault.gallery"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.sandvault.gallery"
        // Android 10: scoped storage, MediaStore's own thumbnails, and saving
        // to Downloads with no storage permission.
        minSdk = 29
        targetSdk = 35
        versionCode = sandVersionCode
        versionName = sandVersionName
    }

    buildFeatures {
        buildConfig = true
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            // Signed with the release key when the build is handed one (the
            // release workflow decodes it from the ANDROID_KEYSTORE_* secrets),
            // so every release installs over the last. Without one, the debug
            // key: it sideloads, but it differs from machine to machine.
            signingConfig = System.getenv("ANDROID_KEYSTORE")?.takeIf { it.isNotEmpty() }?.let { path ->
                signingConfigs.create("release") {
                    storeFile = file(path)
                    storePassword = System.getenv("ANDROID_KEYSTORE_PASSWORD")
                    keyAlias = System.getenv("ANDROID_KEY_ALIAS")?.takeIf { it.isNotEmpty() } ?: "harbor"
                    keyPassword = System.getenv("ANDROID_KEY_PASSWORD")?.takeIf { it.isNotEmpty() }
                        ?: System.getenv("ANDROID_KEYSTORE_PASSWORD")
                }
            } ?: signingConfigs.getByName("debug")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
    lint {
        disable += setOf(
            // Plain HTTP is how SAND runs on a home network, and a private CA
            // is how it runs behind TLS at home (network_security_config.xml).
            "InsecureBaseConfiguration",
            "AcceptsUserCertificates",
            // allowBackup is off; there is nothing for fullBackupContent to say.
            "DataExtractionRules",
            // Versions move on purpose, together, not whenever lint notices.
            "GradleDependency",
        )
    }
}

dependencies {
    implementation(project(":core"))
    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.activity:activity-ktx:1.9.3")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.google.android.material:material:1.12.0")
    // The backup runs under WorkManager: it waits for Wi-Fi or a charger as
    // asked, survives a reboot, and wakes when the camera saves a picture.
    implementation("androidx.work:work-runtime:2.9.1")
}
