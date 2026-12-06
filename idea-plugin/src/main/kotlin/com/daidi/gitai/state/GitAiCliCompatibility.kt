package com.daidi.gitai.state

/** Recognizes the Polisher banner and CLI settings protocol diagnostics. */
internal object GitAiCliCompatibility {
    private val missingSettingsCommand = Regex("""unknown command\s+[\"']?(replace|reset|schema|models)[\"']?""")

    private val ansi = Regex("\u001B\\[[0-9;]*m")

    fun hasPolisherBanner(help: String): Boolean {
        val header = help.lineSequence().firstOrNull().orEmpty().replace(ansi, "").trim()
        return header.removePrefix("✨").trimStart() == "Git AI - Async Commit Polisher"
    }

    fun isSettingsProtocolMismatch(result: GitAiCli.Result): Boolean {
        if (result.success) return false
        val output = "${result.stderr}\n${result.stdout}".lowercase()
        return output.contains("unknown flag: --scope") ||
            output.contains("unknown flag: --json") ||
            output.contains("unknown config key: schema") ||
            output.contains("unknown config key: list") ||
            output.contains("unknown config key: smart_skip") ||
            output.contains("unknown config key: commit_attribution") ||
            missingSettingsCommand.containsMatchIn(output)
    }
}
