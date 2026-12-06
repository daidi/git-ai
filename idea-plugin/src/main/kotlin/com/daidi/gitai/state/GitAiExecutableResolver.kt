package com.daidi.gitai.state

import com.daidi.gitai.settings.GitAiSettingsProtocol
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.attribute.BasicFileAttributes
import java.nio.file.attribute.FileTime

internal enum class CliKind { COMPATIBLE, OUTDATED, CONFLICT }

/** Polling and user actions share probe results until the executable changes or the user retries. */
internal class GitAiExecutableResolver(private val probe: (File) -> CliKind) {
    data class Resolution(val executable: File? = null, val rejected: File? = null, val outdated: File? = null)
    private data class Stamp(val key: Any?, val modified: FileTime, val size: Long)
    private data class Entry(val stamp: Stamp, val kind: CliKind)
    private val cache = mutableMapOf<File, Entry>()

    @Synchronized
    fun resolve(candidates: Sequence<File>): Resolution {
        var compatible: File? = null
        var outdated: File? = null
        for (file in candidates.distinct()) {
            val attributes = try {
                Files.readAttributes(file.toPath(), BasicFileAttributes::class.java)
            } catch (_: IOException) {
                cache.remove(file)
                continue
            }
            if (!attributes.isRegularFile || !Files.isExecutable(file.toPath())) continue
            val stamp = Stamp(attributes.fileKey(), attributes.lastModifiedTime(), attributes.size())
            val entry = cache[file]?.takeIf { it.stamp == stamp } ?: Entry(stamp, probe(file)).also { cache[file] = it }
            when (entry.kind) {
                CliKind.CONFLICT -> return Resolution(rejected = file)
                CliKind.OUTDATED -> if (outdated == null) outdated = file
                CliKind.COMPATIBLE -> if (compatible == null) compatible = file
            }
        }
        return if (compatible != null) Resolution(executable = compatible) else Resolution(outdated = outdated)
    }

    @Synchronized
    fun clear() = cache.clear()
}

/** GUI launches may have a reduced PATH. Keep the managed and package-manager locations as fallbacks. */
internal fun executableCandidates(preferredPath: String?, home: File, path: String, windows: Boolean): Sequence<File> {
    if (preferredPath != null) return sequenceOf(File(preferredPath)).filter { it.isAbsolute }
    val name = if (windows) "git-ai.exe" else "git-ai"
    val known = sequenceOf(
        File(home, ".git-ai/bin/$name"),
        File("/opt/homebrew/bin/$name"),
        File("/usr/local/bin/$name"),
        File(home, "go/bin/$name"),
        File(home, ".cargo/bin/$name"),
        File("/usr/bin/$name"),
    )
    val fromPath = path.splitToSequence(if (windows) ';' else ':')
        .filter { it.isNotBlank() }.map { File(it, name) }
    return (known + fromPath).filter { it.isAbsolute }
}

internal fun probeCli(run: (Array<String>) -> GitAiCli.Result): CliKind {
    val result = run(arrayOf("config", "schema"))
    val schema = if (result.success) GitAiSettingsProtocol.schema(result.stdout) else null
    if (schema?.bindsHookExecutable == true) {
        val config = run(arrayOf("config", "list", "--scope", "global", "--json"))
        if (config.success && GitAiSettingsProtocol.config(config.stdout) != null) return CliKind.COMPATIBLE
    }
    // Only a positively identified older Polisher is eligible for an in-place update.
    val help = run(arrayOf("--help"))
    return if (help.success && GitAiCliCompatibility.hasPolisherBanner(help.stdout)) CliKind.OUTDATED else CliKind.CONFLICT
}
