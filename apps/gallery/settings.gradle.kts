pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "sand-gallery-android"

// :core is plain Kotlin — what is backed up, when, and how it is sent — with
// no Android in it, so its tests run on any JVM. :app is the Android shell
// around it and needs the Android SDK; -PcoreOnly leaves it out, for a
// machine without one.
include(":core")
if (!providers.gradleProperty("coreOnly").isPresent) {
    include(":app")
}
