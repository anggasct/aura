import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    alias(libs.plugins.kotlinMultiplatform)
    alias(libs.plugins.androidApplication)
    alias(libs.plugins.composeMultiplatform)
    alias(libs.plugins.composeCompiler)
    alias(libs.plugins.kotlinSerialization)
}

kotlin {
    androidTarget {
        compilerOptions {
            jvmTarget.set(JvmTarget.JVM_17)
        }
    }

    listOf(
        iosX64(),
        iosArm64(),
        iosSimulatorArm64(),
    ).forEach { iosTarget ->
        iosTarget.binaries.framework {
            baseName = "AuraMobileApp"
            isStatic = true
        }
    }

    sourceSets {
        commonMain.dependencies {
            implementation(compose.runtime)
            implementation(compose.foundation)
            implementation(compose.material3)
            implementation(compose.ui)
            implementation(compose.components.resources)
            implementation(libs.ktor.client.core)
            implementation(libs.ktor.client.content.negotiation)
            implementation(libs.ktor.serialization.kotlinx.json)
            implementation(libs.ktor.client.websockets)
            implementation(libs.kotlinx.coroutines.core)
            implementation(libs.kotlinx.serialization.json)
            implementation(libs.markdown.renderer.m3)
            implementation(libs.markdown.renderer.code)
        }

        commonTest.dependencies {
            implementation(libs.kotlin.test)
            implementation(libs.ktor.client.mock)
            implementation(libs.kotlinx.coroutines.test)
        }

        androidMain.dependencies {
            implementation(libs.androidx.activity.compose)
            implementation(libs.androidx.appcompat)
            implementation(libs.androidx.biometric)
            implementation(libs.androidx.core.ktx)
            implementation(libs.androidx.core.splashscreen)
            implementation(libs.androidx.sqlite)
            implementation(libs.androidx.camera.core)
            implementation(libs.androidx.camera.camera2)
            implementation(libs.androidx.camera.lifecycle)
            implementation(libs.androidx.camera.view)
            implementation(libs.androidx.work.runtime.ktx)
            implementation(libs.firebase.messaging)
            implementation(libs.unifiedpush.connector)
            implementation(libs.ktor.client.okhttp)
            implementation(libs.kotlinx.coroutines.android)
            implementation(libs.sqlcipher.android)
            implementation(libs.bouncycastle.prov)
            implementation(libs.zxing.core)
        }

        androidUnitTest.dependencies {
            implementation(libs.junit)
            implementation(libs.kotlin.test)
            implementation(libs.ktor.client.mock)
            implementation(libs.kotlinx.coroutines.test)
            implementation(libs.bouncycastle.prov)
        }

        iosMain.dependencies {
            implementation(libs.ktor.client.darwin)
        }
    }
}

android {
    namespace = "dev.aura.mobile"
    compileSdk = 35

    val auraVersionCode = providers.gradleProperty("auraVersionCode").orNull?.toIntOrNull() ?: 1
    val auraVersionName = providers.gradleProperty("auraVersionName").orNull?.takeIf { it.isNotBlank() } ?: "0.2.0"
    val debugKeystorePath = providers.environmentVariable("AURA_DEBUG_KEYSTORE_PATH").orNull?.takeIf { it.isNotBlank() }
    val auraServicesHostProp = providers.gradleProperty("auraServicesHost").orNull
    val auraServicesHostEnv = providers.environmentVariable("AURA_SERVICES_HOST").orNull
    val rawServicesHost = auraServicesHostProp ?: auraServicesHostEnv ?: "aura-relay.kirana.dev"
    val auraServicesHost = rawServicesHost
        .trim()
        .removePrefix("https://")
        .removePrefix("http://")
        .trimEnd('/')
        .lowercase()
    require(
        auraServicesHost.none {
            it.isWhitespace() || it == '"' || it == '\\' || it == '/' || it == '?' || it == '#'
        },
    ) {
        "Invalid AURA_SERVICES_HOST: $rawServicesHost"
    }

    fun readSafeBuildConfigString(propName: String, envName: String): String {
        val raw = providers.gradleProperty(propName).orNull
            ?: providers.environmentVariable(envName).orNull
            ?: ""
        val clean = raw.trim()
        require(clean.none { it == '"' || it == '\\' || it == '\n' || it == '\r' }) {
            "Invalid $envName value"
        }
        return clean
    }

    val firebaseAppId = readSafeBuildConfigString("auraFirebaseAppId", "AURA_FIREBASE_APP_ID")
    val firebaseApiKey = readSafeBuildConfigString("auraFirebaseApiKey", "AURA_FIREBASE_API_KEY")
    val firebaseProjectId = readSafeBuildConfigString("auraFirebaseProjectId", "AURA_FIREBASE_PROJECT_ID")
    val firebaseGcmSenderId = readSafeBuildConfigString("auraFirebaseGcmSenderId", "AURA_FIREBASE_GCM_SENDER_ID")

    defaultConfig {
        applicationId = "dev.aura.mobile"
        minSdk = 26
        targetSdk = 35
        versionCode = auraVersionCode
        versionName = auraVersionName
        buildConfigField("String", "AURA_SERVICES_HOST", "\"$auraServicesHost\"")
        buildConfigField("String", "FIREBASE_APP_ID", "\"$firebaseAppId\"")
        buildConfigField("String", "FIREBASE_API_KEY", "\"$firebaseApiKey\"")
        buildConfigField("String", "FIREBASE_PROJECT_ID", "\"$firebaseProjectId\"")
        buildConfigField("String", "FIREBASE_GCM_SENDER_ID", "\"$firebaseGcmSenderId\"")
        manifestPlaceholders["auraServicesHost"] =
            auraServicesHost.ifEmpty { "__aura_disabled_services_host__" }
    }

    if (debugKeystorePath != null) {
        signingConfigs {
            getByName("debug") {
                storeFile = file(debugKeystorePath)
                storePassword = providers.environmentVariable("AURA_DEBUG_STORE_PASSWORD").orElse("android").get()
                keyAlias = providers.environmentVariable("AURA_DEBUG_KEY_ALIAS").orElse("androiddebugkey").get()
                keyPassword = providers.environmentVariable("AURA_DEBUG_KEY_PASSWORD").orElse("android").get()
            }
        }
    }

    packaging {
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }

    buildFeatures {
        buildConfig = true
    }

    flavorDimensions += "distribution"
    productFlavors {
        create("directFoss") {
            dimension = "distribution"
            isDefault = true
            buildConfigField("boolean", "SUPPORTS_RESTRICTED_TELEPHONY", "true")
            buildConfigField("boolean", "ALLOW_SELF_UPDATE", "true")
        }
        create("playStore") {
            dimension = "distribution"
            buildConfigField("boolean", "SUPPORTS_RESTRICTED_TELEPHONY", "false")
            buildConfigField("boolean", "ALLOW_SELF_UPDATE", "false")
        }
    }

    sourceSets {
        getByName("directFoss") {
            manifest.srcFile("src/androidDirectFoss/AndroidManifest.xml")
            res.srcDirs("src/androidDirectFoss/res")
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro",
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}

compose.resources {
    packageOfResClass = "dev.aura.mobile.resources"
}

val verifyPlayStoreDebugManifestCompliance = tasks.register("verifyPlayStoreDebugManifestCompliance") {
    val mergedManifest = layout.buildDirectory.file(
        "intermediates/merged_manifests/playStoreDebug/processPlayStoreDebugManifest/AndroidManifest.xml",
    )
    inputs.file(mergedManifest)
    doLast {
        val manifestFile = mergedManifest.get().asFile
        if (!manifestFile.isFile) {
            throw GradleException("Play Store merged manifest not found at ${manifestFile.path}")
        }
        val content = manifestFile.readText()
        if (content.contains("REQUEST_INSTALL_PACKAGES")) {
            throw GradleException("Play Store merged manifest must not declare REQUEST_INSTALL_PACKAGES")
        }
        if (content.contains("DirectFossUpdateFileProvider") || content.contains(".updateprovider")) {
            throw GradleException("Play Store merged manifest must not declare self-update FileProvider")
        }
    }
}

val verifyPlayStoreReleaseManifestCompliance = tasks.register("verifyPlayStoreReleaseManifestCompliance") {
    val mergedManifest = layout.buildDirectory.file(
        "intermediates/merged_manifests/playStoreRelease/processPlayStoreReleaseManifest/AndroidManifest.xml",
    )
    inputs.file(mergedManifest)
    doLast {
        val manifestFile = mergedManifest.get().asFile
        if (!manifestFile.isFile) {
            throw GradleException("Play Store release merged manifest not found at ${manifestFile.path}")
        }
        val content = manifestFile.readText()
        if (content.contains("REQUEST_INSTALL_PACKAGES")) {
            throw GradleException("Play Store release merged manifest must not declare REQUEST_INSTALL_PACKAGES")
        }
        if (content.contains("DirectFossUpdateFileProvider") || content.contains(".updateprovider")) {
            throw GradleException("Play Store release merged manifest must not declare self-update FileProvider")
        }
    }
}

val disabledServicesHostSentinel = "__aura_disabled_services_host__"

tasks.matching { it.name.startsWith("process") && it.name.endsWith("Manifest") }.configureEach {
    doLast {
        val manifestFiles = outputs.files.files
            .flatMap { root ->
                if (root.isDirectory) root.walkTopDown().filter { it.isFile && it.name == "AndroidManifest.xml" }.toList()
                else if (root.isFile && root.name == "AndroidManifest.xml") listOf(root)
                else emptyList()
            }
        val disabledFilterRegex = Regex(
            """\s*<intent-filter\b[^>]*>(?:(?!</intent-filter>).)*?android:host="$disabledServicesHostSentinel"(?:(?!</intent-filter>).)*?</intent-filter>""",
            setOf(RegexOption.DOT_MATCHES_ALL),
        )
        for (manifestFile in manifestFiles) {
            val content = manifestFile.readText()
            if (content.contains(disabledServicesHostSentinel)) {
                manifestFile.writeText(disabledFilterRegex.replace(content, ""))
            }
        }
    }
}

tasks.matching { it.name == "processPlayStoreDebugManifest" }.configureEach {
    finalizedBy(verifyPlayStoreDebugManifestCompliance)
}

tasks.matching { it.name == "processPlayStoreReleaseManifest" }.configureEach {
    finalizedBy(verifyPlayStoreReleaseManifestCompliance)
}

tasks.matching { it.name == "testPlayStoreDebugUnitTest" }.configureEach {
    dependsOn("processPlayStoreDebugManifest", verifyPlayStoreDebugManifestCompliance)
}

tasks.matching { it.name == "testDirectFossDebugUnitTest" }.configureEach {
    dependsOn("processDirectFossDebugManifest")
}

// The console otherwise shows only the first frame of a failed test, which says
// nothing about where a cancelled coroutine was.
tasks.withType<Test>().configureEach {
    testLogging {
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
    }
}
