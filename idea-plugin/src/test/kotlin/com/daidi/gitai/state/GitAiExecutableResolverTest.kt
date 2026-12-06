package com.daidi.gitai.state

import org.junit.Rule
import org.junit.rules.TemporaryFolder
import java.io.File
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertNull
import kotlin.test.assertTrue

class GitAiExecutableResolverTest {
    @get:Rule
    val temp = TemporaryFolder()

    private val schema = """{"version":1,"binds_hook_executable":true,"fields":[{"key":"model","type":"string"}],"providers":[
        {"id":"p","label":"P","default_base_url":"url","default_model":"m","requires_api_key":false}]}"""

    @Test
    fun `selected executable precedes managed install and PATH on Unix and Windows`() {
        val preferred = File(temp.root, "custom bin/polisher")
        val platforms = if (File.pathSeparatorChar == ';') listOf(true) else listOf(false, true)
        for (windows in platforms) {
            val name = if (windows) "git-ai.exe" else "git-ai"
            val dirs = listOf(File(temp.root, "bin one"), File(temp.root, "bin two"))
            val path = dirs.joinToString(if (windows) ";" else ":") { it.path }
            assertEquals(listOf(preferred), executableCandidates(preferred.path, temp.root, path, windows).toList())
            val candidates = executableCandidates(null, temp.root, path, windows).toList()
            assertEquals(File(temp.root, ".git-ai/bin/$name"), candidates.first())
            assertEquals(dirs.map { File(it, name) }, candidates.takeLast(2))
            if (!windows) {
                assertTrue(File("/opt/homebrew/bin/git-ai") in candidates)
                assertTrue(File("/usr/bin/git-ai") in candidates)
            }
        }
    }

    @Test
    fun `attribution CLI with a version and valid plain config is skipped and never receives other commands`() {
        val foreign = executable("attribution")
        val polisher = executable("polisher")
        val calls = mutableListOf<Pair<File, String>>()
        val resolver = GitAiExecutableResolver { file ->
            probeCli { args ->
                val command = args.joinToString(" ")
                calls.add(file to command)
                when (command) {
                    "config schema" -> if (file == foreign) GitAiCli.Result(false, "", "Error: Unknown config key: schema")
                        else ok(schema)
                    "config list --scope global --json" -> if (file == foreign) GitAiCli.Result(false, "", "Error: Unknown config key: list")
                        else ok("{}")
                    "config" -> ok("{}")
                    "--help" -> ok("Track AI authorship with git-ai")
                    "--version" -> ok("1.7.6")
                    else -> error("Unexpected command: $command")
                }
            }
        }

        val onlyForeign = resolver.resolve(sequenceOf(foreign))
        assertNull(onlyForeign.executable)
        assertEquals(foreign, onlyForeign.rejected)
        for (order in listOf(listOf(foreign, polisher), listOf(polisher, foreign))) {
            val choice = resolver.resolve(order.asSequence())
            assertNull(choice.executable)
            assertEquals(foreign, choice.rejected)
        }
        assertEquals(polisher, resolver.resolve(sequenceOf(polisher)).executable)
        assertEquals(listOf(foreign to "config schema", foreign to "--help", polisher to "config schema",
            polisher to "config list --scope global --json"), calls)
    }

    @Test
    fun `both successful commands and valid protocol responses are required`() {
        for (listResult in listOf(GitAiCli.Result(false, "{}", ""), ok("[]"), ok("""{"model":true}"""))) {
            assertEquals(CliKind.CONFLICT, probeCli { args -> if (args.last() == "schema") ok(schema) else listResult })
        }
        assertEquals(CliKind.CONFLICT, probeCli { ok("{}") })
        assertEquals(CliKind.OUTDATED, probeCli { args ->
            if (args.singleOrNull() == "--help") ok("✨ Git AI - Async Commit Polisher")
            else ok(schema.replace("\"binds_hook_executable\":true,", ""))
        })
        assertEquals(CliKind.OUTDATED, probeCli {
            if (it.singleOrNull() == "--help") ok("✨ Git AI - Async Commit Polisher") else ok("unsupported")
        })
    }

    @Test
    fun `replacing an executable invalidates positive and negative probe results`() {
        val file = executable("git-ai")
        file.writeText("polisher")
        val resolver = GitAiExecutableResolver { if (it.readText() == "polisher") CliKind.COMPATIBLE else CliKind.CONFLICT }
        assertEquals(file, resolver.resolve(sequenceOf(file)).executable)
        val replacement = executable("replacement")
        replacement.writeText("foreign tool")
        Files.setLastModifiedTime(replacement.toPath(), Files.getLastModifiedTime(file.toPath()))
        Files.move(replacement.toPath(), file.toPath(), StandardCopyOption.REPLACE_EXISTING)
        assertNull(resolver.resolve(sequenceOf(file)).executable)
        file.writeText("polisher")
        assertEquals(file, resolver.resolve(sequenceOf(file)).executable)
    }

    @Test
    fun `installer refuses an occupied destination even when another CLI was selected`() {
        val shared = executable("git-ai")
        shared.writeText("attribution")
        assertFailsWith<IllegalArgumentException> { GitAiInstaller.checkInstallDestination(shared) { CliKind.CONFLICT } }
        assertEquals("attribution", shared.readText())
        assertTrue(GitAiInstaller.checkInstallDestination(shared) { CliKind.OUTDATED })
        assertFalse(GitAiInstaller.checkInstallDestination(File(temp.root, "missing")) { error("Unexpected probe") })
    }

    @Test
    fun `side by side install and update preserve foreign binary on success failure and cancellation`() {
        val shared = GitAiInstaller.installDestination(temp.root, "git-ai", false, null)
        shared.parentFile.mkdirs()
        shared.writeText("attribution")
        val isolated = GitAiInstaller.installDestination(temp.root, "git-ai", true, null)
        assertEquals(isolated, GitAiInstaller.installDestination(temp.root, "git-ai", false, isolated.path))
        val source = executable("download")
        val identify = { f: File -> if (f.readText().startsWith("polisher")) CliKind.COMPATIBLE else CliKind.CONFLICT }
        source.writeText("polisher v1")
        GitAiInstaller.publishExecutable(source, isolated, false, identify) {}
        assertEquals("polisher v1", isolated.readText())
        source.writeText("invalid")
        assertFailsWith<IllegalArgumentException> { GitAiInstaller.publishExecutable(source, isolated, false, identify) {} }
        source.writeText("polisher v2")
        assertFailsWith<IllegalStateException> { GitAiInstaller.publishExecutable(source, isolated, false, identify) { error("cancel") } }
        assertEquals("polisher v1", isolated.readText())
        GitAiInstaller.publishExecutable(source, isolated, false, identify) {}
        assertEquals("polisher v2", isolated.readText())
        assertEquals("attribution", shared.readText())
    }

    private fun executable(name: String) = temp.newFile(name).apply { setExecutable(true) }
    private fun ok(stdout: String) = GitAiCli.Result(true, stdout, "")
}
