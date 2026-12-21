package dev.aura.mobile

import dev.aura.mobile.ui.screens.ChatScreenCallbacks
import java.io.BufferedInputStream
import java.io.DataInputStream
import java.io.File
import java.io.InputStream
import java.net.URLDecoder
import java.nio.charset.StandardCharsets
import java.util.jar.JarFile
import kotlin.test.Test
import kotlin.test.assertTrue

class ComposeBytecodeSafetyTest {

    private companion object {
        const val MAX_SCREEN_COMPOSABLE_JVM_PARAMS = 20
        const val MAX_CHAT_SCREEN_JVM_PARAMS = 8
        const val MAX_UI_METHOD_JVM_LOCALS = 220
        const val MAX_CHAT_SCREEN_JVM_LOCALS = 150
        const val COMPOSER_CLASS_NAME = "androidx.compose.runtime.Composer"
        const val SCREENS_PACKAGE_PATH = "dev/aura/mobile/ui/screens"
        const val COMPONENTS_PACKAGE_PATH = "dev/aura/mobile/ui/components"
        const val CLASSFILE_MAGIC = 0xCAFEBABE.toInt()
    }

    @Test
    fun allScreenComposablesStayWithinJvmParameterCeiling() {
        val screenClassEntries = discoverClassEntries(SCREENS_PACKAGE_PATH)
        val topLevelScreenClasses = screenClassEntries
            .filter { !it.binaryName.contains('$') && it.binaryName.endsWith("Kt") }
        assertTrue(
            topLevelScreenClasses.any { it.binaryName == "dev.aura.mobile.ui.screens.ChatScreenKt" },
            "Expected ChatScreenKt to be discovered on test classpath (found ${topLevelScreenClasses.size} classes)",
        )
        assertTrue(
            topLevelScreenClasses.size >= 15,
            "Expected at least 15 top-level screen classes, found ${topLevelScreenClasses.size}",
        )

        val violations = mutableListOf<String>()
        val loader = checkNotNull(ChatScreenCallbacks::class.java.classLoader) { "Missing ClassLoader for ChatScreenCallbacks" }
        for (entry in topLevelScreenClasses) {
            val clazz = loader.loadClass(entry.binaryName)
            for (method in clazz.declaredMethods) {
                val paramTypes = method.parameterTypes
                val isComposable = paramTypes.any { it.name == COMPOSER_CLASS_NAME }
                if (!isComposable) continue
                if (paramTypes.size > MAX_SCREEN_COMPOSABLE_JVM_PARAMS) {
                    violations += "${clazz.simpleName}.${method.name}: ${paramTypes.size} JVM params (limit $MAX_SCREEN_COMPOSABLE_JVM_PARAMS)"
                }
            }
        }

        val chatScreenClass = loader.loadClass("dev.aura.mobile.ui.screens.ChatScreenKt")
        val chatScreenMethod = chatScreenClass.declaredMethods.firstOrNull {
            it.name == "ChatScreen" && it.parameterTypes.any { p -> p.name == COMPOSER_CLASS_NAME }
        }
        assertTrue(chatScreenMethod != null, "ChatScreen composable method not found on ChatScreenKt")
        assertTrue(
            chatScreenMethod.parameterCount <= MAX_CHAT_SCREEN_JVM_PARAMS,
            "ChatScreen has ${chatScreenMethod.parameterCount} JVM params (limit $MAX_CHAT_SCREEN_JVM_PARAMS)",
        )

        assertTrue(
            violations.isEmpty(),
            "Screen composables exceeding JVM parameter ceiling ($MAX_SCREEN_COMPOSABLE_JVM_PARAMS):\n" +
                violations.joinToString("\n"),
        )
    }

    @Test
    fun allUiBytecodeMethodsStayBelowDexRegisterOverflowThreshold() {
        val entries = discoverClassEntries(SCREENS_PACKAGE_PATH) + discoverClassEntries(COMPONENTS_PACKAGE_PATH)
        assertTrue(
            entries.any { it.binaryName == "dev.aura.mobile.ui.screens.ChatScreenKt" },
            "Expected ChatScreenKt bytecode on test classpath",
        )
        assertTrue(
            entries.any { it.binaryName == "dev.aura.mobile.ui.components.SchemaFormRendererKt" },
            "Expected SchemaFormRendererKt bytecode on test classpath",
        )

        val violations = mutableListOf<String>()
        var chatScreenLocals: Int? = null
        for (entry in entries) {
            val methods = entry.openStream().use(::readMethodMaxLocals)
            for (m in methods) {
                if (entry.binaryName == "dev.aura.mobile.ui.screens.ChatScreenKt" && m.name == "ChatScreen") {
                    chatScreenLocals = m.maxLocals
                }
                if (m.maxLocals > MAX_UI_METHOD_JVM_LOCALS) {
                    violations += "${entry.binaryName}.${m.name}: max_locals=${m.maxLocals} (limit $MAX_UI_METHOD_JVM_LOCALS)"
                }
            }
        }

        assertTrue(chatScreenLocals != null, "ChatScreen bytecode Code attribute not found")
        assertTrue(
            chatScreenLocals <= MAX_CHAT_SCREEN_JVM_LOCALS,
            "ChatScreen max_locals=$chatScreenLocals exceeds strict limit $MAX_CHAT_SCREEN_JVM_LOCALS",
        )
        assertTrue(
            violations.isEmpty(),
            "UI bytecode methods exceeding max_locals ceiling ($MAX_UI_METHOD_JVM_LOCALS):\n" +
                violations.joinToString("\n"),
        )
    }

    private data class ClassEntry(
        val binaryName: String,
        val openStream: () -> InputStream,
    )

    private data class MethodLocals(
        val name: String,
        val descriptor: String,
        val maxLocals: Int,
    )

    private fun discoverClassEntries(packagePath: String): List<ClassEntry> {
        val seen = LinkedHashMap<String, ClassEntry>()
        val anchorLocation = ChatScreenCallbacks::class.java.protectionDomain?.codeSource?.location
        if (anchorLocation != null) {
            val decoded = URLDecoder.decode(anchorLocation.path, StandardCharsets.UTF_8.name())
            val rootFile = File(decoded)
            if (rootFile.isDirectory) {
                val pkgDir = File(rootFile, packagePath)
                if (pkgDir.isDirectory) {
                    pkgDir.listFiles()?.forEach { file ->
                        if (file.isFile && file.name.endsWith(".class")) {
                            val simpleName = file.name.removeSuffix(".class")
                            val binaryName = "${packagePath.replace('/', '.')}.$simpleName"
                            seen.putIfAbsent(binaryName, ClassEntry(binaryName) { file.inputStream() })
                        }
                    }
                }
            } else if (rootFile.isFile && rootFile.name.endsWith(".jar")) {
                collectJarEntries(rootFile, packagePath, seen)
            }
        }
        return seen.values.toList()
    }

    private fun collectJarEntries(
        jarFile: File,
        packagePath: String,
        seen: MutableMap<String, ClassEntry>,
    ) {
        val prefix = "$packagePath/"
        JarFile(jarFile).use { jar ->
            val enumEntries = jar.entries()
            while (enumEntries.hasMoreElements()) {
                val je = enumEntries.nextElement()
                if (!je.isDirectory && je.name.startsWith(prefix) && je.name.endsWith(".class")) {
                    val rest = je.name.removePrefix(prefix)
                    if (!rest.contains('/')) {
                        val binaryName = je.name.removeSuffix(".class").replace('/', '.')
                        val bytes = jar.getInputStream(je).use { it.readBytes() }
                        seen.putIfAbsent(binaryName, ClassEntry(binaryName) { bytes.inputStream() })
                    }
                }
            }
        }
    }

    private fun readMethodMaxLocals(input: InputStream): List<MethodLocals> {
        val din = DataInputStream(BufferedInputStream(input))
        val magic = din.readInt()
        if (magic != CLASSFILE_MAGIC) return emptyList()
        din.readUnsignedShort()
        din.readUnsignedShort()

        val cpCount = din.readUnsignedShort()
        val utf8Pool = arrayOfNulls<String>(cpCount)
        var idx = 1
        while (idx < cpCount) {
            when (val tag = din.readUnsignedByte()) {
                1 -> utf8Pool[idx] = din.readUTF()
                3, 4, 9, 10, 11, 12, 17, 18 -> skipFully(din, 4)
                5, 6 -> {
                    skipFully(din, 8)
                    idx++
                }
                7, 8, 16, 19, 20 -> skipFully(din, 2)
                15 -> skipFully(din, 3)
                else -> error("Unsupported constant pool tag: $tag")
            }
            idx++
        }

        din.readUnsignedShort()
        din.readUnsignedShort()
        din.readUnsignedShort()

        val interfacesCount = din.readUnsignedShort()
        skipFully(din, interfacesCount * 2L)

        val fieldsCount = din.readUnsignedShort()
        repeat(fieldsCount) {
            skipFully(din, 6)
            val attrCount = din.readUnsignedShort()
            repeat(attrCount) {
                din.readUnsignedShort()
                val attrLen = din.readInt().toLong() and 0xFFFFFFFFL
                skipFully(din, attrLen)
            }
        }

        val methodsCount = din.readUnsignedShort()
        val results = ArrayList<MethodLocals>(methodsCount)
        repeat(methodsCount) {
            din.readUnsignedShort()
            val nameIdx = din.readUnsignedShort()
            val descIdx = din.readUnsignedShort()
            val name = utf8Pool.getOrNull(nameIdx).orEmpty()
            val desc = utf8Pool.getOrNull(descIdx).orEmpty()
            val attrCount = din.readUnsignedShort()
            var maxLocals = -1
            repeat(attrCount) {
                val attrNameIdx = din.readUnsignedShort()
                val attrLen = din.readInt().toLong() and 0xFFFFFFFFL
                if (utf8Pool.getOrNull(attrNameIdx) == "Code" && attrLen >= 4L) {
                    din.readUnsignedShort()
                    maxLocals = din.readUnsignedShort()
                    skipFully(din, attrLen - 4L)
                } else {
                    skipFully(din, attrLen)
                }
            }
            if (maxLocals >= 0) {
                results += MethodLocals(name = name, descriptor = desc, maxLocals = maxLocals)
            }
        }
        return results
    }

    private fun skipFully(din: DataInputStream, bytes: Long) {
        var remaining = bytes
        while (remaining > 0L) {
            val skipped = din.skip(remaining)
            if (skipped > 0L) {
                remaining -= skipped
            } else {
                if (din.read() == -1) error("Unexpected EOF while skipping $remaining bytes")
                remaining--
            }
        }
    }
}
