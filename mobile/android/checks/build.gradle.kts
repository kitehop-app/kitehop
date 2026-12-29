plugins {
    kotlin("jvm")
    application
}

// Compile the same parser and checks as the phone. Android provides org.json
// on the device, so the JVM-only implementation never ships in either APK.
kotlin.sourceSets.named("main") {
    kotlin.srcDirs("../src/main/kotlin", "../src/androidTest/kotlin")
    kotlin.include(
        "app/kitehop/sample/SampleState.kt",
        "app/kitehop/sample/ChatState.kt",
        "app/kitehop/sample/MessageMarkup.kt",
        "app/kitehop/sample/Formula.kt",
        "app/kitehop/sample/MessageMarkupTest.kt",
        "app/kitehop/sample/ForegroundState.kt",
        "app/kitehop/sample/TransferFiles.kt",
        "app/kitehop/sample/PeerTargets.kt",
        "app/kitehop/sample/SampleStateTest.kt",
    )
}

dependencies {
    implementation("org.commonmark:commonmark:0.26.0")
    implementation("com.vaadin.external.google:android-json:0.0.20131108.vaadin1")
}

application {
    mainClass.set("app.kitehop.sample.SampleStateTest")
}

tasks.check { dependsOn(tasks.run) }
