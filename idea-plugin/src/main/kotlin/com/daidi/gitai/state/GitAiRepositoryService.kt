package com.daidi.gitai.state

import com.intellij.ide.util.PropertiesComponent
import com.intellij.openapi.components.Service
import com.intellij.openapi.components.service
import com.intellij.openapi.project.Project
import git4idea.repo.GitRepositoryManager
import java.io.File
import java.util.concurrent.TimeUnit

private const val SELECTED_REPOSITORY_KEY = "git-ai.selectedRepository"

internal fun preferredRepositoryRoot(
    roots: List<String>,
    persisted: String?,
    projectBasePath: String?,
): String? {
    if (persisted != null && persisted in roots) return persisted
    if (projectBasePath != null) {
        roots.firstOrNull { it == projectBasePath }?.let { return it }
        roots.filter { projectBasePath.startsWith("$it/") || projectBasePath.startsWith("$it\\") }
            .maxByOrNull(String::length)
            ?.let { return it }
    }
    return roots.firstOrNull() ?: projectBasePath
}

/** Owns the active repository selection for projects containing multiple Git roots. */
@Service(Service.Level.PROJECT)
class GitAiRepositoryService(private val project: Project) {
    private data class Binding(val executable: File, val modified: Long, val result: GitAiCli.Result, val at: Long)
    private val bindings = mutableMapOf<String, Binding>()

    /** Migrate installed dispatchers once per root/CLI, including roots discovered after startup. */
    @Synchronized
    internal fun bindHooks(executable: File, roots: List<String>, activeRoot: String?,
                           run: (String) -> GitAiCli.Result): GitAiCli.Result? {
        val modified = executable.lastModified()
        var failure: GitAiCli.Result? = null
        for (root in roots) {
            val now = System.nanoTime()
            val cached = bindings[root]?.takeIf { it.executable == executable && it.modified == modified &&
                (it.result.success || now - it.at < TimeUnit.SECONDS.toNanos(10)) }
            val binding = cached ?: Binding(executable, modified, run(root), now).also { bindings[root] = it }
            if (!binding.result.success && (activeRoot == null || root == activeRoot)) failure = binding.result
        }
        return failure
    }

    @Synchronized
    internal fun invalidateBindings() = bindings.clear()

    fun repositories(): List<String> = GitRepositoryManager.getInstance(project).repositories
        .map { it.root.path }
        .distinct()
        .sorted()

    fun workingDirectory(): String? = preferredRepositoryRoot(
        repositories(),
        PropertiesComponent.getInstance(project).getValue(SELECTED_REPOSITORY_KEY),
        project.basePath,
    )

    fun select(root: String) {
        require(root in repositories()) { "Repository is not part of this project" }
        PropertiesComponent.getInstance(project).setValue(SELECTED_REPOSITORY_KEY, root)
    }

    companion object {
        fun getInstance(project: Project): GitAiRepositoryService = project.service()
    }
}
