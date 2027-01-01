plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("dev.flutter.flutter-gradle-plugin")
}
android {
    namespace = "com.orbitvpn.client"
    compileSdk = flutter.compileSdkVersion
    ndkVersion = flutter.ndkVersion
    defaultConfig {
        applicationId = "com.orbitvpn.client"
        minSdk = 26
        targetSdk = flutter.targetSdkVersion
        versionCode = flutter.versionCode
        versionName = flutter.versionName
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }
    compileOptions { sourceCompatibility = JavaVersion.VERSION_17; targetCompatibility = JavaVersion.VERSION_17 }
    kotlinOptions { jvmTarget = JavaVersion.VERSION_17.toString() }
    sourceSets.getByName("androidTest").assets.srcDir("../../../testdata")
    buildTypes {
        release {
            signingConfig = signingConfigs.getByName("debug") // Sideload build; not a Play Store signing key.
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }
}
flutter { source = "../.." }
val comparisonTun=file("libs/hev-socks5-tunnel.aar")
androidComponents {
    beforeVariants(selector().withBuildType("debug")) { variant ->
        // The optional test adapter requires Android 10. Ordinary builds and
        // the release application retain their Android 8 minimum.
        if(comparisonTun.isFile) variant.minSdk = 29
    }
}
dependencies {
    if(comparisonTun.isFile) androidTestImplementation(files(comparisonTun))
    androidTestImplementation("androidx.test.ext:junit:1.2.1")
    androidTestImplementation("androidx.test:runner:1.6.2")
    androidTestImplementation("com.squareup.okhttp3:mockwebserver:4.12.0")
    androidTestImplementation("com.squareup.okhttp3:okhttp-tls:4.12.0")
    implementation(files("libs/libXray.aar"))
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
}
