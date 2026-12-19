-keepattributes *Annotation*, InnerClasses, Signature, EnclosingMethod

-keep,includedescriptorclasses class dev.aura.mobile.protocol.** { *; }
-keep,includedescriptorclasses class dev.aura.mobile.security.** { *; }
-keep,includedescriptorclasses class dev.aura.mobile.storage.** { *; }

-keepclassmembers class * {
    static kotlinx.serialization.KSerializer serializer(...);
}
-keepclassmembers class *$$serializer {
    static *;
}
-keepclassmembers class *$Companion {
    public kotlinx.serialization.KSerializer serializer(...);
}
-keep @kotlinx.serialization.Serializable class ** { *; }

-keep class net.zetetic.** { *; }
-keep class org.bouncycastle.** { *; }
-keep class androidx.camera.** { *; }
-keep class androidx.biometric.** { *; }
-keep class com.google.zxing.** { *; }
-keep class io.ktor.** { *; }
-keep class okhttp3.** { *; }
-keep class okio.** { *; }

-dontwarn org.slf4j.**
-dontwarn org.bouncycastle.**
-dontwarn javax.naming.**
-dontwarn java.lang.management.**
-dontwarn io.ktor.**
-dontwarn okhttp3.**
-dontwarn okio.**
-dontwarn kotlinx.coroutines.**
-dontwarn org.codehaus.mojo.animal_sniffer.**
-dontwarn org.conscrypt.**
-dontwarn org.openjsse.**
